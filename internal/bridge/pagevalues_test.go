package bridge

import (
	"encoding/json"
	"testing"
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
