package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mailbox"
)

// addressLike finds anything in the journal that looks like an address: a
// multiaddr, a dotted IPv4, an IPv6 with colons.
var addressLike = regexp.MustCompile(`/ip[46]/|/dns|/tcp/|/udp/|/p2p/|\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b|\b[0-9a-f]{1,4}(:[0-9a-f]{0,4}){2,7}\b`)

// journalText is everything the journal holds, in memory and on disk.
func journalText(t *testing.T, j *linkJournal) string {
	t.Helper()
	var b strings.Builder
	raw, _ := json.Marshal(j.snapshot(0))
	b.Write(raw)
	b.WriteByte('\n')
	for _, name := range []string{linkLogName, linkLogOld} {
		raw, _ := os.ReadFile(filepath.Join(j.dir, name))
		b.Write(raw)
	}
	return b.String()
}

// The journal of a real relay-only pair records the link, by kind, and holds
// no address and no message id, in memory or in its file.
func TestLinkJournalRecordsLinksWithoutAddressesOrMessageIDs(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	boot := productionRendezvous(t, ctx)
	desk, phone, textCh, _ := relayOnlyPair(t, ctx, boot)

	phoneID := phone.host.PeerID().String()
	waitUntilf(t, 90*time.Second, func() bool {
		for _, l := range desk.LinkDiagnostics(0).Links {
			if l.Peer == phoneID && l.Kinds == "relay tcp" && l.Role == "own device" {
				return true
			}
		}
		return false
	}, func() string {
		return fmt.Sprintf("the desk never recorded its phone's relayed link: %+v", desk.LinkDiagnostics(0).Links)
	})

	var ids []string
	for i := 0; i < 3; i++ {
		m, err := phone.SendMessage(textCh, fmt.Sprintf("journal probe %d", i), "", "")
		if err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
		ids = append(ids, m.ID)
	}
	waitUntil(t, 30*time.Second, func() bool { return hasMessage(desk, textCh, "journal probe 2") }, "the probes never crossed")

	var up bool
	for _, e := range desk.LinkDiagnostics(0).Recent {
		if e.Event == linkUp && e.Peer == phoneID {
			up = true
		}
	}
	if !up {
		t.Fatalf("no %q line for the phone", linkUp)
	}
	for _, s := range []*Service{desk, phone} {
		text := journalText(t, s.links)
		if loc := addressLike.FindString(text); loc != "" {
			t.Fatalf("the journal holds something address-like (%q):\n%s", loc, text)
		}
		for _, id := range ids {
			if strings.Contains(text, id) {
				t.Fatalf("the journal holds message id %s", id)
			}
		}
		if strings.Contains(text, "journal probe") {
			t.Fatal("the journal holds message text")
		}
		fi, err := os.Stat(filepath.Join(s.dataDir, linkLogName))
		if err != nil {
			t.Fatalf("journal file: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("journal file mode %v, want 0600", fi.Mode().Perm())
		}
	}
}

// The mailbox hooks count; they never keep an envelope id, the mailbox tag,
// or the address a failed request names.
func TestLinkJournalMailboxLinesHoldNoIDs(t *testing.T) {
	dir := t.TempDir()
	s := &Service{links: openLinkJournal(dir)}
	defer s.links.close()

	envID := "00000000000000ab"
	s.noteMailboxDrain(mailbox.Response{OK: true, Envelopes: []mailbox.EnvelopeMsg{{ID: envID, Data: []byte("sealed")}}}, nil)
	s.noteMailboxDrain(mailbox.Response{}, io.ErrShortBuffer)
	s.noteMailboxDrain(mailbox.Response{}, fmt.Errorf("failed to dial 12D3KooWEpWxCZQWzdfhaoLAonXHsrtPWxX1RMq5ocDFVJ5wDmje: /ip4/203.0.113.7/tcp/4001: %w", errors.New("connection refused")))
	s.noteMailboxDrain(mailbox.Response{Error: "box 9f2c... at 203.0.113.7 said no"}, nil)
	s.noteMailboxDeposit(mailbox.Response{Error: "rate limited"}, nil)
	s.noteMailboxDeposit(mailbox.Response{OK: true}, nil) // a deposit taken is not a line

	d := s.LinkDiagnostics(0)
	var got []string
	for _, e := range d.Recent[1:] { // [0] is "core started"
		got = append(got, fmt.Sprintf("%s|%s|%d", e.Event, e.Reason, e.N))
	}
	want := []string{
		linkDrained + "||1",
		linkDrainFailed + "|the answer was larger than the 1 MiB frame|1",
		linkDrainFailed + "|could not reach the rendezvous|1",
		linkDrainRefused + "|another refusal|1",
		linkDepositFail + "|rate limited|1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	text := journalText(t, s.links)
	for _, leak := range []string{envID, "12D3KooW", "203.0", "9f2c"} {
		if strings.Contains(text, leak) {
			t.Fatalf("the journal holds %q:\n%s", leak, text)
		}
	}
}

// A repeated event is one line a minute, carrying how many it stands for.
func TestLinkJournalCoalescesRepeats(t *testing.T) {
	j := openLinkJournal("")
	now := time.Unix(1_800_000_000, 0)
	j.now = func() time.Time { return now }
	for i := 0; i < 5; i++ {
		j.addBurst("k", LinkEntry{Event: linkDrainFailed, Reason: "timed out"})
		now = now.Add(10 * time.Second)
	}
	now = now.Add(time.Minute)
	j.addBurst("k", LinkEntry{Event: linkDrainFailed, Reason: "timed out"})
	d := j.snapshot(0)
	if len(d.Recent) != 3 || d.Recent[1].N != 1 || d.Recent[2].N != 5 {
		t.Fatalf("lines %+v, want the first, then one standing for 5", d.Recent)
	}
	if d.Counts[linkDrainFailed] != 6 {
		t.Fatalf("count %d, want 6", d.Counts[linkDrainFailed])
	}
}

// The file never passes its cap: at the cap it rotates, and the two files
// together stay under twice the cap. The ring keeps its size, and a journal
// opened again reads back what the files hold.
func TestLinkJournalFileStaysUnderItsCap(t *testing.T) {
	dir := t.TempDir()
	j := openLinkJournal(dir)
	e := LinkEntry{
		Event: linkChanged, Peer: "12D3KooWEpWxCZQWzdfhaoLAonXHsrtPWxX1RMq5ocDFVJ5wDmje",
		Account: strings.Repeat("f", 40), Role: "member", Kinds: "direct-v4 quic + relay tcp", Was: "relay tcp",
	}
	// About 250 bytes a line: 20,000 lines is 5 MB written, past two rotations.
	for i := 0; i < 20000; i++ {
		j.add(e)
		if i%997 == 0 {
			for _, name := range []string{linkLogName, linkLogOld} {
				if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.Size() > linkFileCap {
					t.Fatalf("%s is %d bytes, over the %d cap", name, fi.Size(), linkFileCap)
				}
			}
		}
	}
	d := j.snapshot(0)
	if d.FileBytes > 2*linkFileCap {
		t.Fatalf("files hold %d bytes, over 2 × %d", d.FileBytes, linkFileCap)
	}
	if d.FileBytes < linkFileCap {
		t.Fatalf("files hold %d bytes: the rotation lost the older file", d.FileBytes)
	}
	if d.Held != linkRingSize {
		t.Fatalf("ring holds %d, want %d", d.Held, linkRingSize)
	}
	for _, name := range []string{linkLogName, linkLogOld} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if fi.Size() > linkFileCap || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %d bytes, mode %v", name, fi.Size(), fi.Mode().Perm())
		}
	}
	j.close()

	again := openLinkJournal(dir)
	defer again.close()
	d = again.snapshot(0)
	if d.Held != linkRingSize || d.Recent[len(d.Recent)-1].Event != linkStarted || d.Recent[0].Event != linkChanged {
		t.Fatalf("reopened journal holds %d lines, last %+v", d.Held, d.Recent[len(d.Recent)-1])
	}
	if got := again.snapshot(10); len(got.Recent) != 10 {
		t.Fatalf("a limit of 10 gave %d lines", len(got.Recent))
	}
}

// Starting over removes the journal with the rest of the account's data.
func TestResetRemovesTheLinkJournal(t *testing.T) {
	dir := t.TempDir()
	j := openLinkJournal(dir)
	j.add(LinkEntry{Event: linkUp, Peer: "p"})
	j.close()
	if err := os.WriteFile(filepath.Join(dir, linkLogOld), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = resetDataIn(dir)
	for _, name := range []string{linkLogName, linkLogOld} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s survived the reset (%v)", name, err)
		}
	}
}

// A link line is written when how the peer is reached changes, not when a
// second connection of a kind already there opens or closes.
func TestLinkJournalIgnoresCountOnlyChanges(t *testing.T) {
	j := openLinkJournal("")
	at := time.Now()
	for _, kinds := range []string{
		"relay tcp",
		"relay tcp ×2",                  // count only
		"direct-v4 quic + relay tcp ×2", // a direct link beside the relayed one
		"direct-v4 quic ×3 + relay tcp", // counts only
		"relay tcp",                     // the direct link went
		"",
	} {
		j.observe("p", "A", "member", kinds, at)
	}
	var got []string
	for _, e := range j.snapshot(0).Recent[1:] {
		got = append(got, e.Event+"|"+e.Was+"|"+e.Kinds)
	}
	want := []string{
		linkUp + "||relay tcp",
		linkChanged + "|relay tcp ×2|direct-v4 quic + relay tcp ×2",
		linkChanged + "|direct-v4 quic ×3 + relay tcp|relay tcp",
		linkDown + "|relay tcp|",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A peer whose link bounces writes at most linkFlapLimit lines a minute,
// then one "flapping" line; the state it shows stays current.
func TestLinkJournalHoldsAFlappingPeerToALineAMinute(t *testing.T) {
	j := openLinkJournal("")
	now := time.Unix(1_800_000_000, 0)
	j.now = func() time.Time { return now }
	for i := 0; i < 50; i++ {
		kinds := "relay tcp"
		if i%2 == 1 {
			kinds = ""
		}
		j.observe("p", "A", "member", kinds, now)
	}
	d := j.snapshot(0)
	if got := len(d.Recent) - 1; got != linkFlapLimit+1 {
		t.Fatalf("%d lines for 50 changes in a minute, want %d", got, linkFlapLimit+1)
	}
	if d.Recent[len(d.Recent)-1].Event != linkFlapping {
		t.Fatalf("last line %+v", d.Recent[len(d.Recent)-1])
	}
	if len(d.Links) != 0 || d.Counts[linkUp]+d.Counts[linkDown] != 50 {
		t.Fatalf("links %+v counts %v", d.Links, d.Counts)
	}
	now = now.Add(time.Minute)
	j.observe("p", "A", "member", "relay tcp", now)
	if last := j.snapshot(1).Recent[0]; last.Event != linkUp {
		t.Fatalf("a minute later the line is %+v, want a plain link up", last)
	}
}

// A rotation that cannot move the full file aside starts the file again
// instead of letting it grow, and a path that is not a regular file keeps
// the journal off the disk.
func TestLinkJournalCapHoldsWhenRotationFails(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, linkLogOld), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, linkLogOld, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	j := openLinkJournal(dir)
	e := LinkEntry{Event: linkChanged, Peer: strings.Repeat("p", 52), Kinds: "direct-v4 quic + relay tcp", Was: "relay tcp"}
	for i := 0; i < 12000; i++ {
		j.add(e)
	}
	j.close()
	fi, err := os.Stat(filepath.Join(dir, linkLogName))
	if err != nil || fi.Size() > linkFileCap {
		t.Fatalf("file %v, %v: over the cap after a failed rotation", fi.Size(), err)
	}

	other := t.TempDir()
	target := filepath.Join(other, "elsewhere")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(other, linkLogName)); err != nil {
		t.Skip("no symlinks here")
	}
	k := openLinkJournal(other)
	k.add(e)
	k.close()
	if fi, _ := os.Stat(target); fi.Size() != 0 || fi.Mode().Perm() != 0o644 {
		t.Fatalf("the journal wrote through a link: %d bytes, mode %v", fi.Size(), fi.Mode().Perm())
	}
}

// A deposit for a device of this account, or one the journal shows linked,
// is a line naming it; deposits for anyone else are one line for all.
func TestLinkJournalDepositsForStrangersAreCountedTogether(t *testing.T) {
	me, _ := identity.Generate()
	s := &Service{id: me, links: openLinkJournal("")}
	linked, _ := identity.Generate()
	lid, _ := devicePeerID([]byte(linked.PublicKey()))
	s.links.observe(lid.String(), linked.Fingerprint(), "member", "relay tcp limited", time.Now())
	for i := 0; i < 40; i++ {
		other, _ := identity.Generate()
		s.noteDepositFor([]byte(other.PublicKey()))
	}
	s.noteDepositFor([]byte(linked.PublicKey()))
	s.noteDepositFor([]byte(me.PublicKey()))
	var lines []string
	for _, e := range s.LinkDiagnostics(0).Recent {
		if e.Event == linkDeposited {
			lines = append(lines, fmt.Sprintf("%s|%s|%s", e.Peer, e.Role, e.Kinds))
		}
	}
	myID, _ := devicePeerID([]byte(me.PublicKey()))
	want := []string{"||", lid.String() + "|member|relay tcp limited", myID.String() + "|own device|"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("deposit lines:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if n := s.LinkDiagnostics(0).Counts[linkDeposited]; n != 42 {
		t.Fatalf("deposits counted %d, want 42", n)
	}
}
