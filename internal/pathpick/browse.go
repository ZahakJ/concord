// Package pathpick lets the page choose a path on the machine the core runs
// on: through the platform's own file chooser where there is one, and through
// a listing the core serves where there is not.
//
// The listing is the sensitive half. It is a core call that reads the
// filesystem on behalf of a web page, so it is held to three rules, all
// checked here and tested in browse_test.go:
//
//   - It names things and never reads them: names, kinds, sizes, times.
//     Whether a folder looks like a chat export is decided from the names
//     inside it, not from any file's bytes.
//   - It stays under the roots: the user's home and the places data disks are
//     mounted. A path is resolved through every symlink before it is checked,
//     so a link inside the home that points at /etc is refused, and a link
//     that points out is left out of the listing it appears in.
//   - It answers only through the bridge's dispatch, which is behind the
//     bearer token and refused while the App Lock gate is shut.
package pathpick

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// ErrOutside is returned for a path that resolves outside every root.
var ErrOutside = errors.New("that folder is outside the places Concord can browse")

// ErrHidden refuses a listing inside a hidden folder (.ssh, .config) while
// hidden folders are not being shown.
var ErrHidden = errors.New("that folder is hidden; turn on Show hidden to look inside")

// Entry is one row of a listing.
type Entry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Dir    bool   `json:"dir"`
	Size   int64  `json:"size"`            // bytes, for a file
	Items  int    `json:"items,omitempty"` // entries, for a folder that was looked into
	More   bool   `json:"more,omitempty"`  // Items stopped counting
	Mod    int64  `json:"mod"`             // unix seconds
	Hidden bool   `json:"hidden,omitempty"`
	// Export marks a folder whose names look like a chat export (a guild.json,
	// or files named the way DiscordChatExporter names channels), or a .json
	// file named like one channel of it.
	Export bool `json:"export,omitempty"`
	// JSON is how many .json files a folder holds, when it was looked into.
	JSON int `json:"json,omitempty"`
}

// Crumb is one step of the path above a listing.
type Crumb struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Listing is a folder's contents as the browser draws them.
type Listing struct {
	Path      string  `json:"path"`
	Parent    string  `json:"parent,omitempty"` // "" at a root
	Crumbs    []Crumb `json:"crumbs"`
	Entries   []Entry `json:"entries"`
	Export    bool    `json:"export,omitempty"` // this folder itself looks like an export
	Truncated bool    `json:"truncated,omitempty"`
}

// Place is a quick jump in the browser's side list.
type Place struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"` // home | downloads | documents | desktop | drive
}

const (
	maxEntries = 5000 // rows in one listing
	maxProbe   = 400  // sub-folders looked into for the export badge
	probeNames = 2048 // names read from each of them
)

// Rules holds the roots a listing may reach. The zero value is useless; use
// Default or NewRules.
//
// The roots are worked out again on every call (a few stats), so a disk
// mounted after the core started, or the first one under /run/media/$USER,
// appears without a restart.
type Rules struct {
	home  string          // as given
	extra func() []string // as given
}

// roots is one call's view of the rules.
type roots struct {
	real []string // resolved, cleaned, existing; home first when it exists
	lex  []string // the same, plus each root as it was named before resolving
	home string   // resolved, or ""
}

// NewRules builds rules over the given roots. Roots that do not exist are
// dropped; every root is resolved through its symlinks first, so a home that
// is itself a link is compared by where it really is.
func NewRules(home string, extra ...string) *Rules {
	return &Rules{home: home, extra: func() []string { return extra }}
}

// Default is the rules for this machine: the home, and where data disks are
// mounted on it.
func Default() *Rules {
	home, _ := os.UserHomeDir()
	return &Rules{home: home, extra: mountRoots}
}

func (r *Rules) now() *roots {
	s := &roots{}
	add := func(p string) string {
		if p == "" || !filepath.IsAbs(p) {
			return ""
		}
		clean := filepath.Clean(p)
		real, err := filepath.EvalSymlinks(clean)
		if err != nil {
			return ""
		}
		if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
			return ""
		}
		s.lex = append(s.lex, clean)
		for _, have := range s.real {
			if have == real {
				return real
			}
		}
		s.real = append(s.real, real)
		s.lex = append(s.lex, real)
		return real
	}
	s.home = add(r.home)
	if r.extra != nil {
		for _, p := range r.extra() {
			add(p)
		}
	}
	return s
}

// Roots are the resolved roots, home first.
func (r *Rules) Roots() []string { return r.now().real }

// Home is the resolved home, or "".
func (r *Rules) Home() string { return r.now().home }

// within reports whether a resolved path is a root or under one.
func (s *roots) within(real string) bool {
	for _, root := range s.real {
		if under(root, real) {
			return true
		}
	}
	return false
}

// named reports whether a cleaned path, as written and before anything on
// disk is touched, is a root or under one by name.
func (s *roots) named(clean string) bool {
	for _, root := range s.lex {
		if under(root, clean) {
			return true
		}
	}
	return false
}

func under(root, p string) bool {
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.VolumeName(root), filepath.VolumeName(p)) {
		return false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// rootOf is the root a resolved path is under (the longest), or "".
func (s *roots) rootOf(real string) string {
	best := ""
	for _, root := range s.real {
		if under(root, real) && len(root) > len(best) {
			best = root
		}
	}
	return best
}

// Resolve turns a path from the page into the real path it names, refusing
// anything relative, anything that does not exist, and anything that resolves
// outside the roots.
func (r *Rules) Resolve(p string) (string, error) {
	return r.now().resolve(p)
}

// resolve checks the path by name first, and only a path that is under a root
// by name is looked at on disk: everything else gets the one answer
// (ErrOutside) without a stat, so the page cannot ask whether a path exists
// elsewhere, and a UNC path never opens a network connection. Then the real
// path, every link resolved, is checked again.
func (s *roots) resolve(p string) (string, error) {
	p = strings.TrimSpace(p)
	if strings.HasPrefix(p, "~") && s.home != "" && (len(p) == 1 || p[1] == '/' || p[1] == '\\') {
		p = s.home + p[1:]
	}
	if p == "" || !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", errors.New("give a full path, starting from the top of the disk")
	}
	clean := filepath.Clean(p)
	if !s.named(clean) {
		return "", ErrOutside
	}
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", errors.New("there is nothing at that path")
		}
		return "", errors.New("that path can't be read")
	}
	if !s.within(real) {
		return "", ErrOutside
	}
	return real, nil
}

// List lists one folder. Unless hidden is set, names that begin with a dot
// are left out of the listing and a folder below one is refused: .ssh and
// .config are not shown to the page by default.
//
// The folder is read through an os.Root opened on the root it is under, so a
// directory swapped for a link between the check and the read cannot carry
// the listing outside that root.
func (r *Rules) List(p string, hidden bool) (*Listing, error) {
	s := r.now()
	if p == "" {
		p = s.home
	}
	real, err := s.resolve(p)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return nil, errors.New("that path can't be read")
	}
	if !fi.IsDir() {
		// A file: list the folder it is in. The page asked for "where this is".
		real = filepath.Dir(real)
		if !s.within(real) {
			return nil, ErrOutside
		}
	}
	root := s.rootOf(real)
	rel, err := filepath.Rel(root, real)
	if root == "" || err != nil {
		return nil, ErrOutside
	}
	if !hidden && rel != "." {
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			if strings.HasPrefix(part, ".") {
				return nil, ErrHidden
			}
		}
	}
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil, errors.New("that folder can't be opened")
	}
	defer rt.Close()
	dir, err := rt.Open(rel)
	if err != nil {
		return nil, errors.New("that folder can't be opened")
	}
	ents, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return nil, errors.New("that folder can't be opened")
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	out := &Listing{Path: real, Crumbs: s.crumbs(real)}
	if root != real {
		out.Parent = filepath.Dir(real)
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	out.Export = looksLikeExport(names)
	probed := 0
	for _, e := range ents {
		if len(out.Entries) >= maxEntries {
			out.Truncated = true
			break
		}
		if !hidden && strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(real, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			// Followed only to where the rules allow; a link out is not shown
			// at all, so the page never learns what is behind it.
			target, err := filepath.EvalSymlinks(full)
			if err != nil || !s.within(target) {
				continue
			}
			if info, err = os.Stat(target); err != nil {
				continue
			}
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			continue // sockets, devices, pipes: nothing an import reads
		}
		en := Entry{
			Name:   e.Name(),
			Path:   full,
			Dir:    info.IsDir(),
			Mod:    info.ModTime().Unix(),
			Hidden: strings.HasPrefix(e.Name(), "."),
		}
		if en.Dir {
			if probed < maxProbe && !en.Hidden {
				probed++
				en.Items, en.More, en.JSON, en.Export = probe(rt, filepath.Join(rel, e.Name()))
			}
		} else {
			en.Size = info.Size()
			en.Export = channelFileName(e.Name())
		}
		out.Entries = append(out.Entries, en)
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return out, nil
}

// probe reads up to probeNames names in a folder: how many there are, how
// many are .json, and whether they look like an export. Names only.
func probe(rt *os.Root, rel string) (items int, more bool, jsonN int, export bool) {
	f, err := rt.Open(rel)
	if err != nil {
		return 0, false, 0, false
	}
	defer f.Close()
	names, _ := f.Readdirnames(probeNames)
	for _, n := range names {
		if strings.EqualFold(filepath.Ext(n), ".json") {
			jsonN++
		}
	}
	return len(names), len(names) == probeNames, jsonN, looksLikeExport(names)
}

// DiscordChatExporter names a channel's file "Guild - Category - channel
// [123456789012345678].json", with " [part N]" before the extension when it
// splits one; the id is a snowflake.
var dceName = regexp.MustCompile(`\[\d{15,21}\](?: \[part \d+\])?\.json$`)

func channelFileName(name string) bool { return dceName.MatchString(name) }

func looksLikeExport(names []string) bool {
	for _, n := range names {
		if strings.EqualFold(n, "guild.json") || channelFileName(n) {
			return true
		}
	}
	return false
}

// crumbs are the steps from the path's root down to it. Above the root is
// not shown: the browser cannot go there.
func (s *roots) crumbs(real string) []Crumb {
	root := s.rootOf(real)
	if root == "" {
		return nil
	}
	name := filepath.Base(root)
	if root == s.home {
		name = "Home"
	}
	out := []Crumb{{Name: name, Path: root}}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == "." {
		return out
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		out = append(out, Crumb{Name: part, Path: cur})
	}
	return out
}

// Places are the quick jumps: home, its usual folders, and each mounted data
// disk. Only those that exist and are inside the roots.
func (r *Rules) Places() []Place {
	s := r.now()
	var out []Place
	seen := map[string]bool{}
	add := func(name, p, kind string) {
		real, err := s.resolve(p)
		if err != nil || seen[real] {
			return
		}
		if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
			return
		}
		seen[real] = true
		out = append(out, Place{Name: name, Path: real, Kind: kind})
	}
	if s.home != "" {
		add("Home", s.home, "home")
		for _, d := range []struct{ key, name, kind string }{
			{"DOWNLOAD", "Downloads", "downloads"},
			{"DOCUMENTS", "Documents", "documents"},
			{"DESKTOP", "Desktop", "desktop"},
		} {
			// The XDG folder when it is set and allowed, else the usual name.
			n := len(out)
			if x := xdgDir(d.key); x != "" {
				add(d.name, x, d.kind)
			}
			if len(out) == n {
				add(d.name, filepath.Join(s.home, d.name), d.kind)
			}
		}
	}
	for _, root := range s.real {
		if root == s.home {
			continue
		}
		// A mount directory is a place only through what is mounted in it.
		ents, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		if len(ents) > 24 {
			ents = ents[:24]
		}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			add(e.Name(), filepath.Join(root, e.Name()), "drive")
		}
		if runtime.GOOS == "windows" {
			add(root, root, "drive")
		}
	}
	return out
}

// xdgDir reads one XDG user directory from the environment the core was
// started with. The user-dirs file is not parsed: the usual name is right for
// nearly everyone, and a wrong guess only costs a quick place.
func xdgDir(key string) string {
	if v := os.Getenv("XDG_" + key + "_DIR"); v != "" && filepath.IsAbs(v) {
		return v
	}
	return ""
}
