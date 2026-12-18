package pathpick

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Review 13, S3. A path outside the roots gets one answer whether or not
// anything is there: it is refused by name before the disk is touched.
func TestReview13ResolveTellsWhatExistsOutsideTheRoots(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret-project"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewRules(home)
	_, there := r.Resolve(filepath.Join(outside, "secret-project"))
	_, absent := r.Resolve(filepath.Join(outside, "no-such-name"))
	if there == nil || absent == nil {
		t.Fatal("a path outside the roots resolved")
	}
	if there.Error() != absent.Error() {
		t.Fatalf("exists -> %q, absent -> %q", there, absent)
	}
}

// Review 13. Hidden folders of the home are not listed, nor looked inside,
// unless the page asks for hidden names (the Show hidden toggle).
func TestReview13HomeListingNamesHiddenFolders(t *testing.T) {
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".ssh", "id_ed25519"), []byte("k"), 0o600)
	r := NewRules(home)
	if _, err := r.List(filepath.Join(home, ".ssh"), false); !errors.Is(err, ErrHidden) {
		t.Fatalf("listed a hidden folder by default: %v", err)
	}
	top, err := r.List(home, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range top.Entries {
		if e.Hidden {
			t.Fatalf("hidden entry %q listed by default", e.Name)
		}
	}
	l, err := r.List(filepath.Join(home, ".ssh"), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 1 || l.Entries[0].Name != "id_ed25519" || l.Entries[0].Size != 1 {
		t.Fatalf("%+v", l.Entries)
	}
}

// Review 13, S4. A root that appears after the rules were made (the first
// disk under /run/media/$USER) is browsable without a restart.
func TestReview13RootMountedLaterAppears(t *testing.T) {
	home, base := t.TempDir(), t.TempDir()
	media := filepath.Join(base, "media")
	r := NewRules(home, media)
	if _, err := r.List(media, false); err == nil {
		t.Fatal("listed a root that does not exist")
	}
	if err := os.MkdirAll(filepath.Join(media, "disk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.List(filepath.Join(media, "disk"), false); err != nil {
		t.Fatalf("a root mounted later: %v", err)
	}
}
