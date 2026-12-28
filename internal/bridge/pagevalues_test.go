package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// Drafts written through the bridge come back after the account is locked
// and unlocked again, and cannot be read while it is locked.
func TestPageValuesOnlyBehindUnlock(t *testing.T) {
	b := slotBridge(t)
	set, _ := json.Marshal(map[string]string{"concord.draft.c1": "a draft"})
	del, _ := json.Marshal([]string{})
	if _, err := b.Dispatch("WritePageValues", []json.RawMessage{set, del}); err != nil {
		t.Fatal(err)
	}
	if err := b.Logout(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Dispatch("PageValues", nil); err == nil {
		t.Fatal("page values read while locked")
	}
	if _, err := b.Dispatch("PageKey", nil); err == nil {
		t.Fatal("page key released while locked")
	}
	if err := b.Login("ada-pass-1"); err != nil {
		t.Fatal(err)
	}
	v, err := b.Dispatch("PageValues", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := v.(map[string]string); m["concord.draft.c1"] != "a draft" {
		t.Fatalf("got %q", m)
	}
}

// A device-link code is held in memory and handed over once.
func TestLinkCodeHeldOnce(t *testing.T) {
	b := New(t.Context())
	t.Cleanup(b.Close)
	code, _ := json.Marshal("CL1-abc")
	if _, err := b.Dispatch("HoldLinkCode", []json.RawMessage{code}); err != nil {
		t.Fatal(err)
	}
	if v, _ := b.Dispatch("TakeLinkCode", nil); v != "CL1-abc" {
		t.Fatalf("took %v", v)
	}
	if v, _ := b.Dispatch("TakeLinkCode", nil); v != "" {
		t.Fatalf("taken twice: %v", v)
	}
}

// A value past its bound is named, so the page can send the rest without it;
// an accepted batch is announced with the page that wrote it.
func TestWritePageValuesNamesTheBadValueAndAnnounces(t *testing.T) {
	b := slotBridge(t)
	var got []PageValuesChange
	b.OnPageValues = func(c PageValuesChange) { got = append(got, c) }
	err := b.WritePageValues(map[string]string{"concord.prefs": "{}", "bad key": "x"}, nil, "tab-1")
	var ce *CodedError
	if !errors.As(err, &ce) || ce.Code != CodePageValue || ce.Detail.(map[string]string)["key"] != "bad key" {
		t.Fatalf("err %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("a refused batch was announced: %v", got)
	}
	if err := b.WritePageValues(map[string]string{"concord.prefs": "{}"}, []string{"concord.draft.c1"}, "tab-1"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Origin != "tab-1" || got[0].Set["concord.prefs"] != "{}" || got[0].Del[0] != "concord.draft.c1" {
		t.Fatalf("announced %+v", got)
	}
}

// Two pages claiming one waiting message: one gets it, until it releases it
// or the claim lapses.
func TestClaimSendsOneTabAtATime(t *testing.T) {
	b := slotBridge(t)
	a, err := b.ClaimSends("tab-a", []string{"s1"}, nil, false)
	if err != nil || a["s1"].Tab != "tab-a" {
		t.Fatalf("%v %v", a, err)
	}
	c, _ := b.ClaimSends("tab-b", []string{"s1", "s2"}, nil, false)
	if c["s1"].Tab != "tab-a" || c["s2"].Tab != "tab-b" {
		t.Fatalf("claims %v", c)
	}
	// Releasing what another tab holds does nothing.
	c, _ = b.ClaimSends("tab-b", nil, []string{"s1"}, false)
	if c["s1"].Tab != "tab-a" {
		t.Fatalf("released another tab's claim: %v", c)
	}
	c, _ = b.ClaimSends("tab-a", nil, nil, true)
	if _, ok := c["s1"]; ok {
		t.Fatalf("all not released: %v", c)
	}
	// A lapsed claim is nobody's.
	b.mu.Lock()
	b.sendClaims["s2"] = SendClaim{Tab: "tab-b", At: time.Now().Add(-sendClaimTTL - time.Second).UnixMilli()}
	b.mu.Unlock()
	c, _ = b.ClaimSends("tab-a", []string{"s2"}, nil, false)
	if c["s2"].Tab != "tab-a" {
		t.Fatalf("lapsed claim kept: %v", c)
	}
	// Unless its page is still attached: hidden, it cannot renew in time.
	if l := c["s2"].Left; l <= 0 || l > sendClaimTTL.Milliseconds() {
		t.Fatalf("a fresh claim has %d ms left", l)
	}
	old := SendClaim{Tab: "tab-c", At: time.Now().Add(-sendClaimTTL - time.Second).UnixMilli()}
	b.AttachClient("tab-c")
	b.mu.Lock()
	b.sendClaims["s4"] = old
	b.mu.Unlock()
	c, _ = b.ClaimSends("tab-a", []string{"s4"}, nil, false)
	if c["s4"].Tab != "tab-c" || c["s4"].Left <= 0 {
		t.Fatalf("an attached page lost its claim: %v", c)
	}
	// Not for good: a stream can look up long after its page died, and a page
	// that failed to let a claim go never renews it.
	b.mu.Lock()
	b.sendClaims["s5"] = SendClaim{Tab: "tab-c", At: time.Now().Add(-sendClaimAttachedTTL - time.Second).UnixMilli()}
	b.mu.Unlock()
	c, _ = b.ClaimSends("tab-a", []string{"s5"}, nil, false)
	if c["s5"].Tab != "tab-a" {
		t.Fatalf("an attached page kept a claim it never renewed: %v", c)
	}
	// Gone, it lapses like any other.
	b.DropClient("tab-c")
	b.mu.Lock()
	b.sendClaims["s4"] = old
	b.mu.Unlock()
	c, _ = b.ClaimSends("tab-a", []string{"s4"}, nil, false)
	if c["s4"].Tab != "tab-a" {
		t.Fatalf("a page that is gone kept its claim: %v", c)
	}
	if err := b.Logout(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ClaimSends("tab-a", []string{"s3"}, nil, false); err == nil {
		t.Fatal("claimed while locked")
	}
}

// The claims are the session's: the next one starts with none.
func TestClaimSendsEndWithTheSession(t *testing.T) {
	b := slotBridge(t)
	b.AttachClient("tab-a")
	if c, err := b.ClaimSends("tab-a", []string{"s1"}, nil, false); err != nil || len(c) != 1 {
		t.Fatalf("%v %v", c, err)
	}
	if err := b.Logout(); err != nil {
		t.Fatal(err)
	}
	if err := b.Login("ada-pass-1"); err != nil {
		t.Fatal(err)
	}
	if c, err := b.ClaimSends("tab-b", nil, nil, false); err != nil || len(c) != 0 {
		t.Fatalf("claims outlived the session: %v %v", c, err)
	}
}

// Many pages asking at once, coming and going: a message is never two pages'.
func TestClaimSendsConcurrent(t *testing.T) {
	b := slotBridge(t)
	var mu sync.Mutex
	holder := map[string]string{}
	var wg sync.WaitGroup
	for p := range 8 {
		wg.Go(func() {
			tab := fmt.Sprintf("tab-%d", p)
			for i := range 200 {
				id := fmt.Sprintf("s%d", i%5)
				b.AttachClient(tab)
				c, err := b.ClaimSends(tab, []string{id}, nil, false)
				if err != nil {
					t.Error(err)
					return
				}
				if c[id].Tab == tab {
					mu.Lock()
					if h := holder[id]; h != "" {
						t.Errorf("%s is %s's and %s's", id, h, tab)
					}
					holder[id] = tab
					mu.Unlock()

					mu.Lock()
					delete(holder, id)
					mu.Unlock()
					if _, err := b.ClaimSends(tab, nil, []string{id}, i%2 == 0); err != nil {
						t.Error(err)
					}
				}
				b.DropClient(tab)
			}
		})
	}
	wg.Wait()
}

// A held link code is forgotten after linkCodeTTL.
func TestLinkCodeExpires(t *testing.T) {
	b := New(t.Context())
	t.Cleanup(b.Close)
	b.HoldLinkCode("CL1-abc")
	b.mu.Lock()
	b.heldLinkAt = time.Now().Add(-linkCodeTTL - time.Second)
	b.mu.Unlock()
	if c := b.TakeLinkCode(); c != "" {
		t.Fatalf("expired code handed over: %q", c)
	}
}
