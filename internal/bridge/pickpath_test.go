package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZahakJ/concord/internal/pathpick"
)

type countingChooser struct{ n int }

func (c *countingChooser) Name() string { return "fake" }
func (c *countingChooser) Pick(context.Context, pathpick.Request) (string, error) {
	c.n++
	return "/chosen", nil
}

func pickArgs(t *testing.T, vs ...any) []json.RawMessage {
	t.Helper()
	var out []json.RawMessage
	for _, v := range vs {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

// The picker's three calls are refused while the App Lock gate is shut, and
// the native chooser is not opened behind it.
func TestPickerCallsAreRefusedBehindTheGate(t *testing.T) {
	b := slotBridge(t)
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "Downloads"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.SetPathRules(pathpick.NewRules(home))
	c := &countingChooser{}
	b.FindChooser = func() pathpick.Chooser { return c }

	// Open gate: all three answer.
	if _, err := b.Dispatch("BrowseDir", pickArgs(t, home)); err != nil {
		t.Fatalf("BrowseDir: %v", err)
	}
	v, err := b.Dispatch("ImportPicker", nil)
	if err != nil || !v.(PickerInfo).Native || v.(PickerInfo).Via != "fake" {
		t.Fatalf("ImportPicker: %+v %v", v, err)
	}
	if v, err := b.Dispatch("ChooseImportPath", pickArgs(t, true, home)); err != nil || v != "/chosen" {
		t.Fatalf("ChooseImportPath: %v %v", v, err)
	}

	slotID, u := newSecret()
	if err := b.EnrolDeviceSecret(slotID, clone(u), ""); err != nil {
		t.Fatal(err)
	}
	if !b.EngageAppLock() {
		t.Fatal("gate did not close")
	}
	for _, c := range []struct {
		m    string
		args []json.RawMessage
	}{
		{"BrowseDir", pickArgs(t, home)},
		{"ImportPicker", nil},
		{"ChooseImportPath", pickArgs(t, true, "")},
	} {
		_, err := b.Dispatch(c.m, c.args)
		var coded *CodedError
		if !errors.As(err, &coded) || coded.Code != CodeAppLocked {
			t.Errorf("%s behind the gate: %v; want app-locked", c.m, err)
		}
	}
	if c.n != 1 {
		t.Fatalf("the chooser opened %d times; once, before the gate shut", c.n)
	}
}

// BrowseDir holds to the rules: outside the roots is refused.
func TestBrowseDirStaysInside(t *testing.T) {
	b := New(context.Background())
	home := t.TempDir()
	b.SetPathRules(pathpick.NewRules(home))
	if _, err := b.Dispatch("BrowseDir", pickArgs(t, "/etc")); !errors.Is(err, pathpick.ErrOutside) {
		t.Fatalf("/etc: %v", err)
	}
	if _, err := b.Dispatch("BrowseDir", pickArgs(t, "relative")); err == nil {
		t.Fatal("a relative path was listed")
	}
	// A start folder outside is dropped, not passed to the chooser.
	var got pathpick.Request
	b.FindChooser = func() pathpick.Chooser { return reqChooser{&got} }
	if _, err := b.ChooseImportPath(false, "/etc"); err != nil {
		t.Fatal(err)
	}
	if got.Start != "" || got.Folder {
		t.Fatalf("request %+v", got)
	}
}

type reqChooser struct{ got *pathpick.Request }

func (r reqChooser) Name() string { return "req" }
func (r reqChooser) Pick(_ context.Context, q pathpick.Request) (string, error) {
	*r.got = q
	return "", nil
}
