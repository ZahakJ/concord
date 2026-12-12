// Package memepack keeps the user's own meme templates: a folder in the data
// directory (memes/, beside the database) holding images and a manifest.json
// in the format of frontend/public/memes/README.md. The meme editor merges it
// with whatever pack the build bundles.
//
// It exists because release builds ship no templates (the bundled pack is
// third-party images we hold no licence for), and a folder in the data
// directory is the one place a person's own pack survives an update. Nothing
// here is ever part of a build.
//
// Everything that comes in, through the folder or through an import, is
// treated as hostile: file names are checked against one pattern, so no entry
// can name a path outside the folder; nothing is followed through a symlink;
// every image and the manifest have a size cap; and an image is served only
// when its bytes sniff as one of the allowed types. A zip is opened with caps
// on its entry count, its total uncompressed size and its compression ratio.
package memepack

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// DirName is the folder's name inside the data directory.
const DirName = "memes"

// ManifestName is the manifest's name inside the folder.
const ManifestName = "manifest.json"

// The caps. A template at the editor's 600px is a few tens of kilobytes, so
// these leave room for big originals without letting one file eat memory.
const (
	MaxImageBytes    = 4 << 20   // one image
	MaxManifestBytes = 1 << 20   // manifest.json
	MaxTemplates     = 1000      // entries kept in the manifest
	MaxZipBytes      = 100 << 20 // one zip as uploaded
	MaxZipEntries    = 2000      // entries in one zip, directories included
	MaxZipRatio      = 100       // uncompressed / compressed, per entry
	// ratioFloor: entries this small are not held to the ratio. A short
	// manifest of repeated keys can compress past it honestly, and a file
	// this size is no bomb.
	ratioFloor = 64 << 10
)

// MaxImportBytes caps everything one import brings, uncompressed. A variable
// so a test can reach it without building a 200 MB zip.
var MaxImportBytes int64 = 200 << 20

// nameRe is the only shape a template file name may have: no separators, so
// no entry can reach outside the folder.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+\.(webp|png|jpe?g|gif)$`)

// allowedTypes are the sniffed types served.
var allowedTypes = map[string]bool{
	"image/webp": true,
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
}

var (
	// ErrBadName: a file name that is not a plain allowed image name.
	ErrBadName = errors.New("memepack: not an allowed template file name")
	// ErrNotImage: the bytes are not an allowed image type.
	ErrNotImage = errors.New("memepack: not a webp, png, jpeg or gif image")
	// ErrTooLarge: a file over its cap.
	ErrTooLarge = errors.New("memepack: file too large")
	// ErrNotRegular: a symlink or anything else that is not a plain file.
	ErrNotRegular = errors.New("memepack: not a regular file")
	// ErrUnsafeZip: a zip with an absolute or parent-escaping path, or over
	// one of the caps. Nothing from it is imported.
	ErrUnsafeZip = errors.New("memepack: unsafe zip")
	// ErrNothingToImport: no allowed image in what was given.
	ErrNothingToImport = errors.New("memepack: no templates found (webp, png, jpeg or gif images, optionally with a manifest.json)")
)

// ValidName reports whether name is an allowed template file name.
func ValidName(name string) bool {
	return len(name) <= 128 && nameRe.MatchString(name) && name != "." && name != ".."
}

// Template is one manifest entry. Captions and slots are the editor's own
// shapes (src/lib/meme.js); they are passed through after a check that they
// are short lists of flat objects.
type Template struct {
	File     string          `json:"file"`
	Label    string          `json:"label"`
	Tags     []string        `json:"tags,omitempty"`
	TopBar   float64         `json:"topBar,omitempty"`
	Captions json.RawMessage `json:"captions,omitempty"`
	Slots    json.RawMessage `json:"slots,omitempty"`
}

// clean checks an entry and trims it to sane sizes; false drops it.
func (t *Template) clean() bool {
	if !ValidName(t.File) {
		return false
	}
	t.Label = strings.TrimSpace(t.Label)
	if t.Label == "" {
		t.Label = labelFor(t.File)
	}
	if r := []rune(t.Label); len(r) > 80 {
		t.Label = string(r[:80])
	}
	tags := t.Tags[:0:0]
	for _, tag := range t.Tags {
		tag = strings.TrimSpace(tag)
		if tag != "" && len(tag) <= 40 && len(tags) < 32 {
			tags = append(tags, tag)
		}
	}
	t.Tags = tags
	if t.TopBar < 0 || t.TopBar > 1 || t.TopBar != t.TopBar {
		t.TopBar = 0
	}
	var ok bool
	if t.Captions, ok = flatList(t.Captions); !ok {
		return false
	}
	if t.Slots, ok = flatList(t.Slots); !ok {
		return false
	}
	return true
}

// flatList accepts null/absent or a list of at most 16 objects whose values
// are numbers, booleans or short strings, and re-encodes it.
func flatList(raw json.RawMessage) (json.RawMessage, bool) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, true
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil || len(list) > 16 {
		return nil, false
	}
	for _, m := range list {
		if len(m) > 16 {
			return nil, false
		}
		for k, v := range m {
			if len(k) > 32 {
				return nil, false
			}
			switch x := v.(type) {
			case float64, bool:
			case string:
				if len(x) > 32 {
					return nil, false
				}
			default:
				return nil, false
			}
		}
	}
	out, err := json.Marshal(list)
	return out, err == nil
}

// labelFor makes a label from a file name: "distracted_boyfriend.jpg" ->
// "distracted boyfriend".
func labelFor(file string) string {
	base := strings.TrimSuffix(file, path.Ext(file))
	base = strings.NewReplacer("_", " ", "-", " ", ".", " ").Replace(base)
	return strings.TrimSpace(base)
}

// Dir is the templates folder in dataDir. It is not created.
func Dir(dataDir string) string { return filepath.Join(dataDir, DirName) }

// mu serialises imports and removals in this process.
var mu sync.Mutex

// readCapped reads the regular file name in dir, refusing a symlink or
// anything over max. The file is opened and then checked to be the very
// entry Lstat saw, so a swap between the two is caught.
func readCapped(dir, name string, max int64) ([]byte, error) {
	if fi, err := os.Lstat(dir); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, ErrNotRegular
	}
	p := filepath.Join(dir, name)
	before, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if before.Size() > max {
		return nil, ErrTooLarge
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, after) || !after.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Sniff returns the image's MIME type from its bytes, or ErrNotImage.
func Sniff(data []byte) (string, error) {
	t := http.DetectContentType(data)
	if !allowedTypes[t] {
		return "", ErrNotImage
	}
	return t, nil
}

// parseManifest decodes and cleans a manifest, dropping bad entries and
// later duplicates.
func parseManifest(data []byte) ([]Template, error) {
	if len(data) > MaxManifestBytes {
		return nil, ErrTooLarge
	}
	var raw []Template
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("memepack: manifest.json is not a list of templates: %w", err)
	}
	seen := map[string]bool{}
	out := make([]Template, 0, len(raw))
	for _, t := range raw {
		if !t.clean() || seen[t.File] {
			continue
		}
		seen[t.File] = true
		out = append(out, t)
		if len(out) == MaxTemplates {
			break
		}
	}
	return out, nil
}

// List returns the templates in dataDir's folder whose images are present,
// plain files, within the cap. No folder is an empty list.
func List(dataDir string) ([]Template, error) {
	dir := Dir(dataDir)
	data, err := readCapped(dir, ManifestName, MaxManifestBytes)
	if errors.Is(err, os.ErrNotExist) {
		return []Template{}, nil
	}
	if err != nil {
		return nil, err
	}
	all, err := parseManifest(data)
	if err != nil {
		return nil, err
	}
	out := make([]Template, 0, len(all))
	for _, t := range all {
		fi, err := os.Lstat(filepath.Join(dir, t.File))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > MaxImageBytes {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

// Image returns one template image as a data URL, its type sniffed from its
// bytes.
func Image(dataDir, file string) (string, error) {
	if !ValidName(file) {
		return "", ErrBadName
	}
	data, err := readCapped(Dir(dataDir), file, MaxImageBytes)
	if err != nil {
		return "", err
	}
	mime, err := Sniff(data)
	if err != nil {
		return "", err
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// Upload is one file handed to Import: a .zip, an image or a manifest.json.
// Data is base64 (standard), as it crosses the RPC as JSON.
type Upload struct {
	Name string `json:"name"`
	Data string `json:"data"`
}

// Result is what an import did.
type Result struct {
	Added    int `json:"added"`    // templates new to the folder
	Replaced int `json:"replaced"` // templates whose image was replaced
	Skipped  int `json:"skipped"`  // files dropped: not an allowed image, bad name, too large
	Total    int `json:"total"`    // templates in the folder afterwards
}

// collected is what an import's files came to before anything is written.
type collected struct {
	images   map[string][]byte
	manifest []byte
	skipped  int
	bytes    int64
}

func (c *collected) add(name string, data []byte) {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	if strings.EqualFold(base, ManifestName) {
		if len(data) > MaxManifestBytes {
			c.skipped++
			return
		}
		c.manifest = data
		return
	}
	// A phone names its pictures IMG_1234.JPG; the stored name gets the
	// lower-case extension the pattern allows.
	base = lowerExt(base)
	if !ValidName(base) || len(data) > MaxImageBytes {
		c.skipped++
		return
	}
	if _, err := Sniff(data); err != nil {
		c.skipped++
		return
	}
	c.images[base] = data
}

// lowerExt lower-cases a name's extension.
func lowerExt(name string) string {
	ext := path.Ext(name)
	return strings.TrimSuffix(name, ext) + strings.ToLower(ext)
}

// unsafePath reports a zip entry name that is absolute or climbs out.
func unsafePath(name string) bool {
	n := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(n, "/") || (len(n) >= 2 && n[1] == ':') {
		return true
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// addZip opens a zip and adds its allowed files. Any unsafe path, or a cap
// exceeded, fails the whole import.
func (c *collected) addZip(data []byte) error {
	if len(data) > MaxZipBytes {
		return fmt.Errorf("%w: larger than %d MB", ErrUnsafeZip, MaxZipBytes>>20)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("memepack: not a readable zip: %w", err)
	}
	if len(zr.File) > MaxZipEntries {
		return fmt.Errorf("%w: more than %d entries", ErrUnsafeZip, MaxZipEntries)
	}
	for _, f := range zr.File {
		if unsafePath(f.Name) {
			return fmt.Errorf("%w: entry %q leaves the archive", ErrUnsafeZip, f.Name)
		}
	}
	for _, f := range zr.File {
		mode := f.Mode()
		if mode.IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		base := path.Base(f.Name)
		// Symlinks, devices and the like, macOS resource forks, and names
		// that are neither an image nor the manifest are dropped unread.
		if !mode.IsRegular() || strings.HasPrefix(f.Name, "__MACOSX/") ||
			(!ValidName(lowerExt(base)) && !strings.EqualFold(base, ManifestName)) {
			c.skipped++
			continue
		}
		limit := int64(MaxImageBytes)
		if strings.EqualFold(base, ManifestName) {
			limit = MaxManifestBytes
		}
		if f.UncompressedSize64 > uint64(limit) {
			c.skipped++
			continue
		}
		if f.UncompressedSize64 > ratioFloor && f.CompressedSize64 > 0 && f.UncompressedSize64/f.CompressedSize64 > MaxZipRatio {
			return fmt.Errorf("%w: entry %q is compressed more than %d:1", ErrUnsafeZip, f.Name, MaxZipRatio)
		}
		body, err := readEntry(f, limit)
		if errors.Is(err, ErrTooLarge) || errors.Is(err, zip.ErrFormat) {
			// The header lied about the size (the reader stops at the size
			// it declared, with ErrFormat): a bomb, not a big file.
			return fmt.Errorf("%w: entry %q is larger than its header says", ErrUnsafeZip, f.Name)
		}
		if err != nil {
			c.skipped++
			continue
		}
		// The ratio again on what was really read, since the header's
		// sizes are the archive's word only.
		if comp := f.CompressedSize64; len(body) > ratioFloor && (comp == 0 || uint64(len(body))/comp > MaxZipRatio) {
			return fmt.Errorf("%w: entry %q is compressed more than %d:1", ErrUnsafeZip, f.Name, MaxZipRatio)
		}
		c.bytes += int64(len(body))
		if c.bytes > MaxImportBytes {
			return fmt.Errorf("%w: more than %d MB uncompressed", ErrUnsafeZip, MaxImportBytes>>20)
		}
		c.add(f.Name, body)
	}
	return nil
}

// readEntry reads at most limit bytes of a zip entry; more is ErrTooLarge.
func readEntry(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, ErrTooLarge
	}
	return body, nil
}

// Import validates uploads and writes the allowed templates into dataDir's
// folder, merging with what is there: an entry already in the manifest is
// replaced by the import's. Nothing is written when the uploads hold no
// allowed image or a zip is unsafe.
func Import(dataDir string, uploads []Upload) (Result, error) {
	c := &collected{images: map[string][]byte{}}
	for _, u := range uploads {
		if int64(len(u.Data)) > (MaxZipBytes/3+1)*4 {
			return Result{}, fmt.Errorf("%w: %s", ErrTooLarge, u.Name)
		}
		data, err := base64.StdEncoding.DecodeString(u.Data)
		if err != nil {
			return Result{}, fmt.Errorf("memepack: %s could not be read", u.Name)
		}
		if strings.HasSuffix(strings.ToLower(u.Name), ".zip") {
			if err := c.addZip(data); err != nil {
				return Result{}, err
			}
			continue
		}
		c.bytes += int64(len(data))
		if c.bytes > MaxImportBytes {
			return Result{}, fmt.Errorf("%w: more than %d MB in one import", ErrTooLarge, MaxImportBytes>>20)
		}
		c.add(u.Name, data)
	}
	if len(c.images) == 0 {
		return Result{Skipped: c.skipped}, ErrNothingToImport
	}

	// The import's entries: from its manifest where it names an image it
	// brought, then a plain entry for every other image, in name order.
	var incoming []Template
	if c.manifest != nil {
		if m, err := parseManifest(c.manifest); err == nil {
			for _, t := range m {
				if _, ok := c.images[t.File]; ok {
					incoming = append(incoming, t)
				}
			}
		}
	}
	named := map[string]bool{}
	for _, t := range incoming {
		named[t.File] = true
	}
	var rest []string
	for name := range c.images {
		if !named[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	for _, name := range rest {
		incoming = append(incoming, Template{File: name, Label: labelFor(name)})
	}

	mu.Lock()
	defer mu.Unlock()
	dir := Dir(dataDir)
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		return Result{}, fmt.Errorf("memepack: %s is not a folder", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Result{}, err
	}
	var existing []Template
	if data, err := readCapped(dir, ManifestName, MaxManifestBytes); err == nil {
		existing, _ = parseManifest(data)
	}
	index := map[string]int{}
	for i, t := range existing {
		index[t.File] = i
	}
	res := Result{Skipped: c.skipped}
	merged := existing
	for _, t := range incoming {
		if i, ok := index[t.File]; ok {
			merged[i] = t
			res.Replaced++
			continue
		}
		if len(merged) >= MaxTemplates {
			res.Skipped++
			delete(c.images, t.File)
			continue
		}
		index[t.File] = len(merged)
		merged = append(merged, t)
		res.Added++
	}
	for name, data := range c.images {
		if err := writeAtomic(dir, name, data); err != nil {
			return Result{}, err
		}
	}
	out, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return Result{}, err
	}
	if err := writeAtomic(dir, ManifestName, out); err != nil {
		return Result{}, err
	}
	res.Total = len(merged)
	return res, nil
}

// writeAtomic writes name in dir through a temporary file and a rename, which
// replaces a symlink at name rather than writing through it.
func writeAtomic(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".import-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

// RemoveAll deletes the folder and everything in it. A symlink in its place
// is removed itself; what it points at is not touched.
func RemoveAll(dataDir string) error {
	mu.Lock()
	defer mu.Unlock()
	dir := Dir(dataDir)
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return os.Remove(dir)
	}
	return os.RemoveAll(dir)
}
