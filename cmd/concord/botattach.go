package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/imgmeta"
)

// The "attach" command: a bot sends files the way a person's composer does.
//
// Nothing here seals, cleans or sizes a file on its own. It reads a local
// file and hands it to the same Service calls the composer makes, so the
// metadata stripping (imageclean, bmffmeta), the encryption, the size limits
// and the large-file path are the ones every person's file goes through, and
// a file the composer would hold for "send as it is" is held here too unless
// the command says "mode":"asis".

// The composer's split (Composer.svelte, lib/largefile.js), which mirrors the
// core's own caps (attach.go maxAttachmentPlain and maxFilePlain): a picture
// goes inline up to 5 MiB, any file goes in one piece up to 25 MiB, and a
// larger one streams down the large-file path up to app.MaxDirectFileSize.
const (
	botInlineImageMax = 5 << 20
	botOnePieceMax    = 25 << 20
)

// maxAttachFiles bounds one command, as a person sends a handful at a time.
const maxAttachFiles = 10

// botFile is one validated file, open for reading.
type botFile struct {
	f    *os.File
	name string
	size int64
	mime string
}

// openBotFile opens a file the bot was asked to send.
//
// root (CONCORD_BOT_FILES) is the one directory a bot may send from; with none
// set, attach is off. The path must be absolute and name a regular file, not
// a symlink, a device or a FIFO. Everything that decides is read from the
// file as opened, not from the path that named it: its real path (the
// descriptor's, where the system says it) must lie under root and outside
// /proc, /sys and /dev, and the file must not be one the bot's identity is
// made of (a file at the top of home, the data directory, or anything under
// its mls folder), compared by file identity, so a hard link or a second
// mount of the data directory is still refused.
func openBotFile(p, home, root string) (*botFile, error) {
	switch {
	case root == "":
		return nil, errors.New("sending files is off: set CONCORD_BOT_FILES to the directory this bot may send from")
	case !filepath.IsAbs(root):
		return nil, fmt.Errorf("CONCORD_BOT_FILES %q is not an absolute path", root)
	case home == "" || !filepath.IsAbs(home):
		return nil, fmt.Errorf("the bot's data directory %q is not an absolute path", home)
	case !filepath.IsAbs(p):
		return nil, fmt.Errorf("%q: the path must be absolute", p)
	}
	p = filepath.Clean(p)
	lst, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if lst.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%q is a symlink; give the file itself", p)
	}
	if !lst.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", p)
	}
	// Non-blocking, so a FIFO swapped in after the check cannot hang the bot;
	// SameFile below then refuses it.
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	refuse := func(format string, a ...any) (*botFile, error) {
		_ = f.Close()
		return nil, fmt.Errorf(format, a...)
	}
	fst, err := f.Stat()
	if err != nil || !os.SameFile(lst, fst) || !fst.Mode().IsRegular() {
		return refuse("%q changed while it was being opened", p)
	}
	real, err := openedPath(f, p)
	if err != nil {
		return refuse("%q: cannot tell where it is: %v", p, err)
	}
	for _, sys := range []string{"/proc", "/sys", "/dev"} {
		if within(real, sys) {
			return refuse("%q is a system file and is never sent", p)
		}
	}
	if !within(real, realDir(root)) {
		return refuse("%q is outside CONCORD_BOT_FILES", p)
	}
	if inBotIdentity(real, realDir(home)) || isIdentityFile(fst, realDir(home)) {
		return refuse("%q is part of the bot's own identity and is never sent", p)
	}
	size := fst.Size()
	switch {
	case size == 0:
		return refuse("%q is empty; there is nothing in it to send", p)
	case size > app.MaxDirectFileSize:
		return refuse("%q is over the %d GB a file can be", p, app.MaxDirectFileSize>>30)
	}
	return &botFile{f: f, name: filepath.Base(p), size: size, mime: mimeOf(p, f)}, nil
}

// openedPath is where an open file really is: the descriptor's own path on
// Linux, which no later rename or swapped directory can change, and the
// resolved name elsewhere.
func openedPath(f *os.File, p string) (string, error) {
	if runtime.GOOS == "linux" {
		return os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
	}
	return filepath.EvalSymlinks(p)
}

// maxIdentityScan bounds the walk of the mls folder; past it, everything left
// is assumed to be identity and the check refuses rather than guesses.
const maxIdentityScan = 10000

// isIdentityFile reports whether fi is the same file as one the bot's identity
// is made of, by device and inode, wherever else it is linked or mounted.
func isIdentityFile(fi os.FileInfo, home string) bool {
	ents, err := os.ReadDir(home)
	if err != nil {
		return false // no data directory, no identity in it
	}
	// Stat, not Lstat: an identity file that is a symlink protects what it
	// points at, wherever that is.
	same := func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && os.SameFile(fi, info)
	}
	for _, e := range ents {
		if same(filepath.Join(home, e.Name())) {
			return true
		}
	}
	n, hit := 0, false
	_ = filepath.WalkDir(filepath.Join(home, "mls"), func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if n++; n > maxIdentityScan {
			hit = true
			return fs.SkipAll
		}
		if same(path) {
			hit = true
			return fs.SkipAll
		}
		return nil
	})
	return hit
}

func realDir(d string) string {
	if r, err := filepath.EvalSymlinks(d); err == nil {
		return r
	}
	return filepath.Clean(d)
}

// within reports whether p is dir or lies under it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// inBotIdentity reports whether p is a file the bot's identity is made of: a
// file at the top of its data directory or anything under its MLS state.
// Subdirectories a bot keeps its own files in (pictures to post, fetched
// attachments) stay sendable.
func inBotIdentity(p, home string) bool {
	if !within(p, home) {
		return false
	}
	rel, _ := filepath.Rel(home, p)
	first, _, nested := strings.Cut(rel, string(filepath.Separator))
	return !nested || first == "mls"
}

// mimeOf names a file's type as a browser would from its name, falling back
// to the bytes. The core reads what a file is from its bytes in any case; the
// type only labels the card a recipient sees.
func mimeOf(p string, f *os.File) string {
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(p))); t != "" {
		if mt, _, err := mime.ParseMediaType(t); err == nil {
			return mt
		}
	}
	head := make([]byte, 512)
	n, _ := f.ReadAt(head, 0)
	if mt, _, err := mime.ParseMediaType(http.DetectContentType(head[:n])); err == nil {
		return mt
	}
	return "application/octet-stream"
}

// attach sends files into a channel, the way the composer does: one file as
// its own message with the caption in it, several as ONE message, every file
// and then the caption (app.SendAlbum). Every file is opened and checked
// before anything is sent, so a bad path sends nothing, and an album goes
// only once every file in it is ready. It returns the id of the message sent,
// in a list as it was when each file went as a message of its own.
func (b *bot) attach(channelID string, c botCommand) ([]string, error) {
	mode := strings.ToLower(strings.TrimSpace(c.Mode))
	switch mode {
	case "", "clean", "asis", "droptext":
	default:
		return nil, fmt.Errorf("attach: mode is \"clean\", \"asis\" or \"droptext\", not %q", c.Mode)
	}
	files := make([]*botFile, 0, len(c.Files))
	defer func() {
		for _, f := range files {
			_ = f.f.Close()
		}
	}()
	for _, p := range c.Files {
		f, err := openBotFile(p, b.home, b.filesRoot)
		if err != nil {
			return nil, fmt.Errorf("attach: %w", err)
		}
		files = append(files, f)
	}
	replyTo := strings.TrimSpace(c.ReplyTo)
	if len(files) == 1 {
		m, err := b.sendOne(channelID, files[0], mode, replyTo, c.Text, c.Spoiler)
		if err != nil {
			return nil, fmt.Errorf("attach: %s: %w", files[0].name, err)
		}
		return []string{m.ID}, nil
	}
	parts := make([]app.AlbumPart, 0, len(files))
	ok := false
	defer func() {
		if ok {
			return
		}
		for _, p := range parts {
			if p.Staged != "" {
				b.svc.DiscardStagedFile(p.Staged)
			} else {
				b.svc.DiscardPreparedAttachment(p.Prepared)
			}
		}
	}()
	for _, f := range files {
		p, err := b.preparePart(f, mode, c.Spoiler)
		if err != nil {
			return nil, fmt.Errorf("attach: %s: %w (nothing was sent)", f.name, err)
		}
		parts = append(parts, p)
	}
	m, err := b.svc.SendAlbum(channelID, parts, c.Text, replyTo, "", "")
	if err != nil {
		return nil, fmt.Errorf("attach: %w (nothing was sent)", err)
	}
	ok = true
	return []string{m.ID}, nil
}

// smallFile reads a file that goes in one piece and says how the composer
// would send it: as an inline picture (with its size) or as a file.
func smallFile(f *botFile) (uri string, picture bool, w, h int, err error) {
	plain := make([]byte, f.size)
	if _, err := io.ReadFull(f.f, plain); err != nil {
		return "", false, 0, 0, err
	}
	if _, err := f.f.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		return "", false, 0, 0, errors.New("the file grew while it was being read")
	}
	b64 := base64.StdEncoding.EncodeToString(plain)
	// A picture the app can show goes inline, as the composer stages it: by
	// its bytes, not its name, and only when its size can be read. The core
	// strips its metadata (imageclean). Any other picture, or one over the
	// inline cap, goes as a file and is cleaned or held there.
	if sub := imgmeta.Format(plain); sub != "" && sub != "isobmff" && len(plain) <= botInlineImageMax {
		if w, h, err := imgmeta.Size(plain); err == nil && w > 0 && h > 0 {
			return "data:image/" + sub + ";base64," + b64, true, w, h, nil
		}
	}
	return "data:" + f.mime + ";base64," + b64, false, 0, 0, nil
}

// stage streams a large file down the large-file path and returns its
// staged id.
func (b *bot) stage(f *botFile) (string, error) {
	ticket, err := b.svc.BeginFileIngest(f.size, f.mime, f.name)
	if err != nil {
		return "", err
	}
	st, err := b.svc.IngestFile(ticket, f.f)
	if err != nil {
		return "", err
	}
	return st.ID, nil
}

// preparePart readies one file of an album: staged when large, prepared
// (cleaned and sealed, not sent) otherwise.
func (b *bot) preparePart(f *botFile, mode string, spoiler bool) (app.AlbumPart, error) {
	if f.size > botOnePieceMax {
		id, err := b.stage(f)
		if err != nil {
			return app.AlbumPart{}, err
		}
		return app.AlbumPart{Staged: id, Mode: mode}, nil
	}
	uri, picture, w, h, err := smallFile(f)
	if err != nil {
		return app.AlbumPart{}, err
	}
	item := app.AttachmentItem{Kind: "file", DataURL: uri, Filename: f.name, Mode: mode}
	if picture {
		item = app.AttachmentItem{Kind: "image", DataURL: uri, W: w, H: h, Spoiler: spoiler}
	}
	id, err := b.svc.PrepareAttachment(item)
	if err != nil {
		return app.AlbumPart{}, err
	}
	return app.AlbumPart{Prepared: id}, nil
}

// sendOne sends one file down the composer's path for its size and kind.
func (b *bot) sendOne(channelID string, f *botFile, mode, replyTo, text string, spoiler bool) (domain.Message, error) {
	if f.size > botOnePieceMax {
		id, err := b.stage(f)
		if err != nil {
			return domain.Message{}, err
		}
		m, err := b.svc.SendStagedFile(channelID, id, mode, text, replyTo, "", "")
		if err != nil {
			b.svc.DiscardStagedFile(id)
		}
		return m, err
	}
	uri, picture, w, h, err := smallFile(f)
	if err != nil {
		return domain.Message{}, err
	}
	if picture {
		return b.svc.SendAttachment(channelID, uri, w, h, replyTo, spoiler, "", "", text, "")
	}
	switch mode {
	case "asis":
		return b.svc.SendFileAsIs(channelID, uri, f.name, replyTo, text, "")
	case "droptext":
		return b.svc.SendFileWithoutText(channelID, uri, f.name, replyTo, text, "")
	}
	return b.svc.SendFile(channelID, uri, f.name, replyTo, text, "")
}
