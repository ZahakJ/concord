package bridgecmd

import (
	"bytes"
	"context"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/mirror"
	"github.com/ZahakJ/concord/internal/mirror/discordnet"
	"github.com/ZahakJ/concord/internal/mirror/hostproto"
	"github.com/ZahakJ/concord/internal/store"
)

type fakeWatch struct {
	st  app.MirrorState
	mu  sync.Mutex
	pol *app.BridgePolicy
}

func (f *fakeWatch) Guilds() []domain.Guild { return []domain.Guild{{ID: "g"}} }
func (f *fakeWatch) MirrorPolicy(string, string) *app.BridgePolicy {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pol == nil {
		return nil
	}
	cp := *f.pol
	return &cp
}
func (f *fakeWatch) BridgeState() app.MirrorState { return f.st }
func (f *fakeWatch) set(p *app.BridgePolicy) {
	f.mu.Lock()
	f.pol = p
	f.mu.Unlock()
}

func endStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "concord.db"), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func hasToken(t *testing.T, st app.MirrorState) bool {
	t.Helper()
	_, ok, err := st.MirrorSecret(mirror.SecretToken)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// An end newer than the policy the token was kept under erases it before
// anything else runs.
func TestEndErasesTheToken(t *testing.T) {
	endPoll = 20 * time.Millisecond
	w := &fakeWatch{st: endStore(t), pol: &app.BridgePolicy{State: "on", Seq: 3}}
	if err := sealToken(w, []byte("token")); err != nil {
		t.Fatal(err)
	}
	off := &app.BridgePolicy{State: "off", Seq: 4, OffAt: 1}
	w.set(off)
	if _, err := awaitLive(context.Background(), w, "g", off); !errors.Is(err, ErrMirrorEnded) {
		t.Fatalf("awaitLive: %v", err)
	}
	if hasToken(t, w.st) {
		t.Fatal("the token outlived the end")
	}
	if _, ok, _ := w.st.MirrorSecret(secretTokenEdition); ok {
		t.Fatal("the token's seq outlived the end")
	}
}

// A token kept with no seq, by a build before this, is ended too; a pause,
// no policy, or no token ends nothing.
func TestEndErasesAnUndatedToken(t *testing.T) {
	st := endStore(t)
	if endedForToken(st, &app.BridgePolicy{State: "off", Seq: 1, OffAt: 1}) {
		t.Fatal("an end with no token held erased something")
	}
	if err := st.SetMirrorSecret(mirror.SecretToken, []byte("token")); err != nil {
		t.Fatal(err)
	}
	if !endedForToken(st, &app.BridgePolicy{State: "off", Seq: 1, OffAt: 1}) {
		t.Fatal("an undated token survived an end")
	}
	if endedForToken(st, &app.BridgePolicy{State: "paused", Seq: 9}) || endedForToken(st, nil) {
		t.Fatal("a pause, or no policy, ended the mirror")
	}
}

// A token kept while the old end was held is a reconnect's: it is kept,
// whatever the clocks say, and the mirror waits for the new policy. A later
// end erases it.
func TestReconnectTokenSurvivesTheOldEnd(t *testing.T) {
	endPoll = 20 * time.Millisecond
	off := &app.BridgePolicy{State: "off", Seq: 5, OffAt: 4102444800} // dated far ahead
	w := &fakeWatch{st: endStore(t), pol: off}
	if err := sealToken(w, []byte("new token")); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		w.set(&app.BridgePolicy{State: "on", Seq: 6})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pol, err := awaitLive(ctx, w, "g", off)
	if err != nil || pol.State != "on" {
		t.Fatalf("awaitLive: %v %+v", err, pol)
	}
	if !hasToken(t, w.st) {
		t.Fatal("the reconnect's token was erased by the old end")
	}
	if erased, err := endIfEnded(&fakeWatch{st: w.st, pol: &app.BridgePolicy{State: "off", Seq: 7, OffAt: 1}}, nil, nil); err != nil || !erased || hasToken(t, w.st) {
		t.Fatalf("a later end did not erase it: %v %v", erased, err)
	}
}

// The watch erases on the end, not on a pause, and keeps watching: a
// reconnect's token is erased by the next end too.
func TestWatchEndErasesEachEnd(t *testing.T) {
	endPoll = 20 * time.Millisecond
	w := &fakeWatch{st: endStore(t), pol: &app.BridgePolicy{State: "on", Seq: 1}}
	if err := sealToken(w, []byte("token")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ends := make(chan struct{}, 4)
	go watchEnd(ctx, w, nil, func() { ends <- struct{}{} })
	w.set(&app.BridgePolicy{State: "paused", Seq: 2})
	time.Sleep(100 * time.Millisecond)
	if len(ends) != 0 || !hasToken(t, w.st) {
		t.Fatal("a pause ended the mirror")
	}
	w.set(&app.BridgePolicy{State: "off", Seq: 3, OffAt: 1})
	select {
	case <-ends:
	case <-time.After(5 * time.Second):
		t.Fatal("the end was not seen")
	}
	if hasToken(t, w.st) {
		t.Fatal("the token outlived the end")
	}
	if err := sealToken(w, []byte("reconnect")); err != nil { // kept under the end itself
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if !hasToken(t, w.st) {
		t.Fatal("the old end erased the reconnect's token")
	}
	w.set(&app.BridgePolicy{State: "off", Seq: 5, OffAt: 1})
	select {
	case <-ends:
	case <-time.After(5 * time.Second):
		t.Fatal("the second end was not seen")
	}
	if hasToken(t, w.st) {
		t.Fatal("the reconnect's token outlived the second end")
	}
}

// An ended mirror stops the runner, says "ended", and leaves no token in
// the session for a "keep" to start it again from.
func TestChildReportsTheEnd(t *testing.T) {
	s, _, out, _ := newTestSession(&fakeDiscord{})
	t.Cleanup(func() { log.SetOutput(nil) })
	tok, err := discordnet.ParseToken(testToken)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.tok, s.raw = tok, []byte(testToken)
	s.mu.Unlock()
	fatal := make(chan error, 1)
	done := make(chan struct{})
	s.startRunner(context.Background(), func(context.Context) error { defer close(done); return ErrMirrorEnded }, fatal)
	<-done
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-fatal:
		t.Fatalf("the end was reported fatal, so the app would start it again: %v", err)
	default:
	}
	s.w.mu.Lock()
	got := out.String()
	s.w.mu.Unlock()
	if !strings.Contains(got, `"error":"ended"`) {
		t.Fatalf("no ended event: %q", got)
	}
	if _, _, ok := s.held(); ok || s.raw != nil {
		t.Fatal("the session still holds the token")
	}
}

// Editions are told apart by who signed them, not by a number alone: a new
// owner counts from his own seq, and his end still erases a token kept
// under the old owner's higher one. One edition at the top seq, told only
// by its nonce, ends a token kept under another.
func TestEndByAnotherSignerOrNonce(t *testing.T) {
	w := &fakeWatch{st: endStore(t), pol: &app.BridgePolicy{State: "on", Seq: 40, Signer: "OLD"}}
	if err := sealToken(w, []byte("token")); err != nil {
		t.Fatal(err)
	}
	if !endedForToken(w.st, &app.BridgePolicy{State: "off", Seq: 2, Signer: "NEW", OffAt: 1}) {
		t.Fatal("a new owner's end at a lower seq was missed")
	}
	w.set(&app.BridgePolicy{State: "on", Seq: 1 << 53, Signer: "OLD", Nonce: 1})
	if err := sealToken(w, []byte("token")); err != nil {
		t.Fatal(err)
	}
	if !endedForToken(w.st, &app.BridgePolicy{State: "off", Seq: 1 << 53, Signer: "OLD", Nonce: 2, OffAt: 1}) {
		t.Fatal("an end at the top seq was missed")
	}
}

// A keep of the sealed token after the end erased it starts nothing.
func TestKeepAfterEraseRefused(t *testing.T) {
	s, c, _, _ := newTestSession(&fakeDiscord{})
	t.Cleanup(func() { log.SetOutput(nil) })
	tok, err := discordnet.ParseToken(testToken)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.tok = tok // read from the store at start; erased since
	s.mu.Unlock()
	c.sealed = nil
	if ev := ask(s, hostproto.Request{Op: "keep"}); ev.Error != "no-token" {
		t.Fatalf("keep after the erase: %+v", ev)
	}
}
