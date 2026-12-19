package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/chunkstore"
	"github.com/ZahakJ/concord/internal/filecrypt"
	cnet "github.com/ZahakJ/concord/internal/net"
)

// connectAll connects every service to every other directly.
func connectAll(t *testing.T, ctx context.Context, ss ...*Service) {
	t.Helper()
	for i, a := range ss {
		for _, b := range ss[i+1:] {
			if err := a.host.Connect(ctx, b.host.AddrInfo()); err != nil {
				t.Fatalf("connect: %v", err)
			}
		}
	}
}

// waitMessage waits until s holds the message id and returns it.
func waitHeld(t *testing.T, s *Service, id string) {
	t.Helper()
	waitFor(t, 60*time.Second, func() bool {
		_, ok, _ := s.store.MessageByID(id)
		return ok
	}, "the file's message never arrived")
}

// plainOf reads a held file's plaintext through the read endpoint.
func plainOf(t *testing.T, s *Service, ch string, tok filecrypt.Token) []byte {
	t.Helper()
	res := get(t, s, readTicketURL(t, s, ch, tok), "")
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("read: %d %s", res.StatusCode, b)
	}
	return b
}

// countingHooks records what each side of a transfer did.
type countingHooks struct {
	mu        sync.Mutex
	written   map[int64]int
	reqHeld   int // chunks asked for that were already held
	servedBy  map[peer.ID]int
	requested map[peer.ID]int // chunks asked for, by source
	requests  map[peer.ID]int // chunk requests made, by source
}

func newCounting() *countingHooks {
	return &countingHooks{written: map[int64]int{}, servedBy: map[peer.ID]int{}, requested: map[peer.ID]int{}, requests: map[peer.ID]int{}}
}

func (c *countingHooks) receiver(s *Service) {
	s.files.hooks.written = func(i int64) {
		c.mu.Lock()
		c.written[i]++
		c.mu.Unlock()
	}
	s.files.hooks.requested = func(from peer.ID, idx []int64, held []bool) {
		c.mu.Lock()
		c.requested[from] += len(idx)
		c.requests[from]++
		for _, h := range held {
			if h {
				c.reqHeld++
			}
		}
		c.mu.Unlock()
	}
}

func (c *countingHooks) server(s *Service) {
	s.files.hooks.served = func(to peer.ID, _ int64) {
		c.mu.Lock()
		c.servedBy[s.host.AddrInfo().ID]++
		c.mu.Unlock()
	}
}

// Two hosts: a member pulls a file the other sent and reads it whole.
func TestLargeFileTwoHosts(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b)
	body := randomBytes(11, 9*filecrypt.ChunkSize+333)
	m, tok := sendLarge(t, a, ch, body, "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	c := newCounting()
	c.receiver(b)
	if err := b.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	if got := plainOf(t, b, ch, tok); !bytes.Equal(got, body) {
		t.Fatal("received file differs")
	}
	for i := int64(0); i < 10; i++ {
		if c.written[i] != 1 {
			t.Fatalf("chunk %d written %d times", i, c.written[i])
		}
	}
	if st, _ := b.LargeFileStatus(tok.String()); !st.Complete || st.Have != 10 {
		t.Fatalf("status %+v", st)
	}
	// A second fetch of a complete file asks nobody anything.
	before := c.requested[a.host.AddrInfo().ID]
	if err := b.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	if c.requested[a.host.AddrInfo().ID] != before {
		t.Fatal("a complete file was asked for again")
	}
}

// Three hosts: the receiver pulls from both the sender and a member who
// already holds the file. That member then serves wrong bytes: it is
// dropped, the file still completes from the sender, and nothing wrong is
// written.
func TestLargeFileThreeHostsAndABadSource(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b, c)
	body := randomBytes(12, 40*filecrypt.ChunkSize)
	m, tok := sendLarge(t, a, ch, body, "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	waitHeld(t, c, m.ID)
	if err := b.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	// Both sources serve when both are honest.
	cnt := newCounting()
	cnt.server(a)
	cnt.server(b)
	cnt.receiver(c)
	if err := c.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	if cnt.servedBy[a.host.AddrInfo().ID] == 0 || cnt.servedBy[b.host.AddrInfo().ID] == 0 {
		t.Fatalf("served by %v: want both sources", cnt.servedBy)
	}
	if got := plainOf(t, c, ch, tok); !bytes.Equal(got, body) {
		t.Fatal("three-host file differs")
	}

	// A second file, and b lies about every chunk.
	body2 := randomBytes(13, 24*filecrypt.ChunkSize+5)
	m2, tok2 := sendLarge(t, a, ch, body2, "application/zip", "y.zip", "clean")
	waitHeld(t, b, m2.ID)
	waitHeld(t, c, m2.ID)
	if err := b.fetchLargeFile(ctx, ch, tok2); err != nil {
		t.Fatal(err)
	}
	b.files.hooks.corruptServe = func(peer.ID) bool { return true }
	cnt2 := newCounting()
	cnt2.receiver(c)
	if err := c.fetchLargeFile(ctx, ch, tok2); err != nil {
		t.Fatal(err)
	}
	if got := plainOf(t, c, ch, tok2); !bytes.Equal(got, body2) {
		t.Fatal("file from a lying source differs")
	}
	for i, n := range cnt2.written {
		if n != 1 {
			t.Fatalf("chunk %d written %d times", i, n)
		}
	}
	// One request at most per worker of b's went out: the first wrong chunk
	// drops b for the rest of the transfer.
	if n := cnt2.requests[b.host.AddrInfo().ID]; n > fileStreamsPerSource {
		t.Fatalf("made %d requests to the lying source", n)
	}
}

// A transfer killed at random points and resumed never asks for a chunk it
// already verified, and writes each chunk once.
func TestLargeFileResumeAfterRandomKills(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b)
	const chunks = 48
	body := randomBytes(14, chunks*filecrypt.ChunkSize-77)
	m, tok := sendLarge(t, a, ch, body, "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	c := newCounting()
	c.receiver(b)
	id := chunkstore.IDString(tok.FileID)
	r := rand.New(rand.NewPCG(7, 7))
	kills := 0
	var killAt atomic.Int64
	var writes atomic.Int64
	countWrite := b.files.hooks.written
	b.files.hooks.written = func(i int64) {
		countWrite(i)
		// Kill the download from inside its own worker, the moment the
		// round's chunk count is reached: other workers are mid-request.
		if writes.Add(1) == killAt.Load() {
			b.files.mu.Lock()
			if d := b.files.downloads[id]; d != nil {
				d.cancel()
			}
			b.files.mu.Unlock()
		}
	}
	for round := 0; round < 60; round++ {
		st, _ := b.LargeFileStatus(tok.String())
		if st.Complete {
			break
		}
		killAt.Store(writes.Load() + 1 + int64(r.IntN(6)))
		if err := b.fetchLargeFile(ctx, ch, tok); err != nil {
			kills++
		}
		waitFor(t, 10*time.Second, func() bool {
			b.files.mu.Lock()
			defer b.files.mu.Unlock()
			return b.files.downloads[id] == nil
		}, "a killed download never ended")
	}
	if st, _ := b.LargeFileStatus(tok.String()); !st.Complete {
		t.Fatalf("not complete after the kills: %+v", st)
	}
	if kills < 3 {
		t.Fatalf("only %d kills landed", kills)
	}
	if c.reqHeld != 0 {
		t.Fatalf("%d chunks asked for after they were verified", c.reqHeld)
	}
	for i := int64(0); i < chunks; i++ {
		if c.written[i] != 1 {
			t.Fatalf("chunk %d written %d times", i, c.written[i])
		}
	}
	if got := plainOf(t, b, ch, tok); !bytes.Equal(got, body) {
		t.Fatal("resumed file differs")
	}
	t.Logf("%d kills, every chunk written once, none asked for twice", kills)
}

// A restart of the receiving process resumes from what it verified.
func TestLargeFileResumeAfterRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	dir := t.TempDir()
	b := startServiceDir(t, ctx, dir)
	g := guildWith(t, a, b)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b)
	body := randomBytes(15, 30*filecrypt.ChunkSize)
	m, tok := sendLarge(t, a, ch, body, "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	if _, err := b.startDownload(ch, tok, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool {
		st, _ := b.LargeFileStatus(tok.String())
		return st.Have >= 5
	}, "no progress")
	b.Close()
	b2 := startServiceDir(t, ctx, dir)
	st, _ := b2.LargeFileStatus(tok.String())
	if !st.Held || st.Have < 5 || st.Complete && st.Have != 30 {
		t.Fatalf("after the restart: %+v", st)
	}
	held := map[int64]bool{}
	if f, release, err := b2.files.acquire(chunkstore.IDString(tok.FileID)); err == nil {
		for i := int64(0); i < 30; i++ {
			held[i] = f.Have(i)
		}
		release()
	}
	c := newCounting()
	c.receiver(b2)
	connectAll(t, ctx, a, b2)
	waitFor(t, 30*time.Second, func() bool {
		return b2.guildHasMember(g.ID, b2.presence(a.host.AddrInfo().ID).Fingerprint)
	}, "the restarted member does not see the sender")
	if err := b2.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	for i, n := range c.written {
		if held[i] || n != 1 {
			t.Fatalf("chunk %d (held before restart: %v) written %d times", i, held[i], n)
		}
	}
	if c.reqHeld != 0 {
		t.Fatal("asked for chunks held before the restart")
	}
	if got := plainOf(t, b2, ch, tok); !bytes.Equal(got, body) {
		t.Fatal("restarted file differs")
	}
}

// A peer outside the file's guild gets, for every request, exactly what a
// member gets for a file nobody holds.
func TestLargeFileNonMemberGetsTheEmptyAnswer(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, member, outsider := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, member)
	ch := g.Channels[0].ID
	other, err := outsider.CreateGuild("elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	_ = other
	connectAll(t, ctx, a, member, outsider)
	_, tok := sendLarge(t, a, ch, randomBytes(16, 3*filecrypt.ChunkSize), "application/zip", "x.zip", "clean")
	id := chunkstore.IDString(tok.FileID)
	unknown := fmt.Sprintf("%x", sha256.Sum256([]byte("nobody holds this")))
	aID := a.host.AddrInfo().ID
	ask := func(from *Service, req fileRequest) [][]byte {
		raw, _ := json.Marshal(req)
		var frames [][]byte
		if err := from.host.RequestFile(ctx, aID, raw, cnet.FileLimits{}, func(f []byte) error {
			frames = append(frames, bytes.Clone(f))
			return nil
		}); err != nil {
			t.Fatalf("request: %v", err)
		}
		return frames
	}
	waitFor(t, 30*time.Second, func() bool { return a.presence(member.host.AddrInfo().ID).Fingerprint != "" }, "no hello from the member")
	waitFor(t, 30*time.Second, func() bool { return a.presence(outsider.host.AddrInfo().ID).Fingerprint != "" }, "no hello from the outsider")
	for _, op := range []fileRequest{{Op: "m"}, {Op: "h"}, {Op: "c", I: 0, N: 3}, {Op: "c", I: 1, N: 16}} {
		known, nobody := op, op
		known.F, nobody.F = id, unknown
		got := ask(outsider, known)
		want := ask(member, nobody)
		if !equalFrames(got, want) {
			t.Errorf("op %s: outsider got %d frames %v, unknown file answers %d frames", op.Op, len(got), lens(got), len(want))
		}
		for _, f := range got {
			if len(f) != 0 {
				t.Errorf("op %s: the outsider got bytes", op.Op)
			}
		}
		if real := ask(member, known); len(real) == 0 || len(real[0]) == 0 {
			t.Errorf("op %s: the member got nothing", op.Op)
		}
	}
}

func equalFrames(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func lens(fs [][]byte) []int {
	var out []int
	for _, f := range fs {
		out = append(out, len(f))
	}
	return out
}

// Upload fairness: no account (all its devices together) holds more than
// its share of serving slots, and the total is bounded.
func TestServeLimiterFairness(t *testing.T) {
	l := newServeLimiter()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	p1, p2 := "account-one", "account-two"
	for i := 0; i < fileServePerPeer; i++ {
		if !l.acquire(ctx, p1) {
			t.Fatal("slot refused under the per-peer bound")
		}
	}
	if l.acquire(ctx, p1) {
		t.Fatal("a peer got more than its share")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if !l.acquire(ctx2, p2) {
		t.Fatal("another peer was starved")
	}
	// A waiting peer gets the slot freed for it.
	got := make(chan bool)
	go func() { got <- l.acquire(ctx2, p1) }()
	time.Sleep(20 * time.Millisecond)
	l.release(p1)
	if !<-got {
		t.Fatal("a freed slot was not handed on")
	}
	// The total bound.
	l2 := newServeLimiter()
	for i := 0; i < fileServeTotal; i++ {
		if !l2.acquire(ctx2, fmt.Sprint(i)) {
			t.Fatal("refused under the total")
		}
	}
	ctx3, cancel3 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel3()
	if l2.acquire(ctx3, "late") {
		t.Fatal("over the total")
	}
}

// 100 MiB between two local nodes over loopback, end to end: sealing at the
// sender, pull, verification and disk at the receiver. Run with
// CONCORD_FILE_BENCH=1 (heavy lane).
func TestLargeFile100MiBBetweenLocalNodes(t *testing.T) {
	if os.Getenv("CONCORD_FILE_BENCH") != "1" {
		t.Skip("set CONCORD_FILE_BENCH=1 (heavy lane)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b)
	body := randomBytes(17, 100<<20)
	start := time.Now()
	m, tok := sendLarge(t, a, ch, body, "video/mp4", "film.bin", "asis")
	prep := time.Since(start)
	waitHeld(t, b, m.ID)
	start = time.Now()
	if err := b.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	xfer := time.Since(start)
	if got := plainOf(t, b, ch, tok); sha256.Sum256(got) != sha256.Sum256(body) {
		t.Fatal("100 MiB file differs")
	}
	conns := b.host.ConnAddrs(a.host.AddrInfo().ID)
	t.Logf("100 MiB: prepare (seal at sender) %v; transfer %v (%.0f MB/s) over %v", prep.Round(time.Millisecond),
		xfer.Round(time.Millisecond), float64(100<<20)/xfer.Seconds()/1e6, conns)
}

// A slow link: a run of chunks may take longer than the time a source has
// to start answering, and is not cut off while it keeps moving.
func TestLargeFileSlowSourceIsNotCutOff(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	old := fileReqTimeout
	fileReqTimeout = 400 * time.Millisecond
	t.Cleanup(func() { fileReqTimeout = old })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b)
	body := randomBytes(18, 64*filecrypt.ChunkSize)
	m, tok := sendLarge(t, a, ch, body, "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	a.files.hooks.served = func(peer.ID, int64) { time.Sleep(60 * time.Millisecond) }
	var failed atomic.Int64
	b.files.hooks.requestFailed = func(error) { failed.Add(1) }
	if err := b.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	if n := failed.Load(); n != 0 {
		t.Fatalf("%d chunk requests cut off on a slow but moving link", n)
	}
	if got := plainOf(t, b, ch, tok); !bytes.Equal(got, body) {
		t.Fatal("slow file differs")
	}
}
