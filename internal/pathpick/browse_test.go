package pathpick

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tree builds a home and a mount beside it, and an outside folder that
// neither covers:
//
//	base/home/Downloads/export/{guild.json, "G - c [123456789012345678].json"}
//	base/home/notes.txt
//	base/mnt/data/archive/
//	base/outside/secret.txt
func tree(t *testing.T) (base string, r *Rules) {
	t.Helper()
	base = t.TempDir()
	mk := func(p string) {
		if err := os.MkdirAll(filepath.Join(base, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wr := func(p, body string) {
		if err := os.WriteFile(filepath.Join(base, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("home/Downloads/export")
	mk("home/Documents")
	mk("home/.cache")
	mk("mnt/data/archive")
	mk("outside")
	wr("home/Downloads/export/guild.json", "{}")
	wr("home/Downloads/export/G - c [123456789012345678].json", "{}")
	wr("home/notes.txt", "hello")
	wr("outside/secret.txt", "nope")
	return base, NewRules(filepath.Join(base, "home"), filepath.Join(base, "mnt"))
}

func TestResolveRefusesWhatIsNotAFullPathUnderARoot(t *testing.T) {
	base, r := tree(t)
	for _, p := range []string{
		"",
		"relative/path",
		"../outside",
		filepath.Join(base, "outside"),
		filepath.Join(base, "home", "..", "outside"),
		filepath.Join(base, "home", "Downloads", "..", "..", "outside", "secret.txt"),
		"/",
		filepath.Join(base, "home", "missing"),
		filepath.Join(base, "home") + "\x00/x",
	} {
		if got, err := r.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) = %q; want refused", p, got)
		}
	}
	for _, p := range []string{
		filepath.Join(base, "home"),
		filepath.Join(base, "home", "Downloads", "export"),
		filepath.Join(base, "mnt", "data", "archive"),
		filepath.Join(base, "home", "Downloads", ".", "export") + string(filepath.Separator),
	} {
		if _, err := r.Resolve(p); err != nil {
			t.Errorf("Resolve(%q): %v; want allowed", p, err)
		}
	}
}

// A root's sibling that shares its name as a prefix is not under it.
func TestPrefixSiblingIsNotInside(t *testing.T) {
	base, r := tree(t)
	if err := os.MkdirAll(filepath.Join(base, "homework"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(filepath.Join(base, "homework")); !errors.Is(err, ErrOutside) {
		t.Fatalf("homework beside home: %v; want ErrOutside", err)
	}
}

func TestSymlinkEscapeIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base, r := tree(t)
	link := filepath.Join(base, "home", "escape")
	if err := os.Symlink(filepath.Join(base, "outside"), link); err != nil {
		t.Fatal(err)
	}
	// Browsing through the link is refused...
	if _, err := r.List(link, true); !errors.Is(err, ErrOutside) {
		t.Fatalf("List through a link out: %v; want ErrOutside", err)
	}
	if _, err := r.Resolve(filepath.Join(link, "secret.txt")); !errors.Is(err, ErrOutside) {
		t.Fatalf("Resolve through a link out: %v; want ErrOutside", err)
	}
	// ...and the link is left out of the listing it sits in.
	l, err := r.List(filepath.Join(base, "home"), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range l.Entries {
		if e.Name == "escape" {
			t.Fatal("a link pointing out of the roots was listed")
		}
	}
	// A link to /etc by absolute path, the same.
	if err := os.Symlink("/etc", filepath.Join(base, "home", "etc")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.List(filepath.Join(base, "home", "etc"), true); !errors.Is(err, ErrOutside) {
		t.Fatalf("List of a link to /etc: %v; want ErrOutside", err)
	}
}

// A link that stays inside (home -> the data mount, as on a machine whose big
// disk is linked into the home) is followed, and lists as where it lands.
func TestSymlinkInsideIsFollowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base, r := tree(t)
	link := filepath.Join(base, "home", "data")
	if err := os.Symlink(filepath.Join(base, "mnt", "data"), link); err != nil {
		t.Fatal(err)
	}
	l, err := r.List(link, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(l.Path, filepath.Join("mnt", "data")) {
		t.Fatalf("listed %q; want the resolved mount path", l.Path)
	}
	home, _ := r.List(filepath.Join(base, "home"), true)
	found := false
	for _, e := range home.Entries {
		if e.Name == "data" {
			found = e.Dir
		}
	}
	if !found {
		t.Fatal("a link inside the roots should list as a folder")
	}
}

// A home that is itself reached through a link is compared by where it is.
func TestLinkedHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base, _ := tree(t)
	// The temp dir may itself sit under a link; "the real path" means real.
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "h")
	if err := os.Symlink(filepath.Join(base, "home"), alias); err != nil {
		t.Fatal(err)
	}
	r := NewRules(alias)
	if _, err := r.List(filepath.Join(alias, "Downloads"), true); err != nil {
		t.Fatalf("through the home's own link: %v", err)
	}
	if _, err := r.List(filepath.Join(base, "home", "Downloads"), true); err != nil {
		t.Fatalf("by the real path: %v", err)
	}
}

func TestListingNamesExportsAndNeverReadsFiles(t *testing.T) {
	base, r := tree(t)
	// A file nobody may read still lists by name and size: nothing is opened.
	locked := filepath.Join(base, "home", "Downloads", "export", "locked.json")
	if err := os.WriteFile(locked, []byte("12345"), 0o000); err != nil {
		t.Fatal(err)
	}
	l, err := r.List(filepath.Join(base, "home", "Downloads"), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 1 || !l.Entries[0].Dir || !l.Entries[0].Export {
		t.Fatalf("entries %+v; want one export folder", l.Entries)
	}
	if l.Entries[0].JSON != 3 || l.Entries[0].Items != 3 {
		t.Fatalf("probe %+v; want 3 json of 3 items", l.Entries[0])
	}
	if l.Parent != filepath.Join(r.Home()) {
		t.Fatalf("parent %q", l.Parent)
	}
	in, err := r.List(filepath.Join(base, "home", "Downloads", "export"), true)
	if err != nil {
		t.Fatal(err)
	}
	if !in.Export {
		t.Fatal("the export folder itself should be marked")
	}
	sizes := map[string]int64{}
	marked := map[string]bool{}
	for _, e := range in.Entries {
		sizes[e.Name], marked[e.Name] = e.Size, e.Export
	}
	if sizes["locked.json"] != 5 {
		t.Fatalf("size of an unreadable file: %d", sizes["locked.json"])
	}
	if !marked["G - c [123456789012345678].json"] || marked["guild.json"] || marked["locked.json"] {
		t.Fatalf("export marks %v", marked)
	}
}

func TestListingAFileListsItsFolder(t *testing.T) {
	base, r := tree(t)
	l, err := r.List(filepath.Join(base, "home", "notes.txt"), true)
	if err != nil {
		t.Fatal(err)
	}
	if l.Path != r.Home() {
		t.Fatalf("listed %q; want the home", l.Path)
	}
}

func TestRootHasNoParentAndCrumbsStartAtIt(t *testing.T) {
	base, r := tree(t)
	l, err := r.List(filepath.Join(base, "home"), true)
	if err != nil {
		t.Fatal(err)
	}
	if l.Parent != "" {
		t.Fatalf("a root's parent %q; the browser must not go above it", l.Parent)
	}
	l, _ = r.List(filepath.Join(base, "home", "Downloads", "export"), true)
	var names []string
	for _, c := range l.Crumbs {
		names = append(names, c.Name)
	}
	if strings.Join(names, "/") != "Home/Downloads/export" {
		t.Fatalf("crumbs %v", names)
	}
	// Hidden folders are listed but marked, and not probed.
	l, _ = r.List(filepath.Join(base, "home"), true)
	for _, e := range l.Entries {
		if e.Name == ".cache" && !e.Hidden {
			t.Fatal(".cache not marked hidden")
		}
	}
}

func TestTildeIsTheHome(t *testing.T) {
	_, r := tree(t)
	got, err := r.Resolve("~/Downloads")
	if err != nil || got != filepath.Join(r.Home(), "Downloads") {
		t.Fatalf("~/Downloads -> %q, %v", got, err)
	}
	if _, err := r.Resolve("~root"); err == nil {
		t.Fatal("~user must not expand")
	}
}

func TestPlacesAreInsideAndExist(t *testing.T) {
	base, r := tree(t)
	t.Setenv("XDG_DOWNLOAD_DIR", "")
	t.Setenv("XDG_DOCUMENTS_DIR", filepath.Join(base, "outside"))
	ps := r.Places()
	kinds := map[string]string{}
	for _, p := range ps {
		kinds[p.Kind+":"+p.Name] = p.Path
	}
	if kinds["home:Home"] == "" || kinds["downloads:Downloads"] == "" || kinds["drive:data"] == "" {
		t.Fatalf("places %+v", ps)
	}
	if got := kinds["documents:Documents"]; got != filepath.Join(r.Home(), "Documents") {
		t.Fatalf("Documents %q: an XDG folder outside the roots falls back to the usual one", got)
	}
	if _, ok := kinds["desktop:Desktop"]; ok {
		t.Fatal("a missing Desktop was offered")
	}
}

func TestChannelFileNames(t *testing.T) {
	for name, want := range map[string]bool{
		"Guild - Text Channels - general [123456789012345678].json":          true,
		"Guild - Text Channels - general [123456789012345678] [part 2].json": true,
		"general.json":           false,
		"guild.json":             false,
		"photo [12].json":        false,
		"x [123456789012345678]": false,
	} {
		if got := channelFileName(name); got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
}
