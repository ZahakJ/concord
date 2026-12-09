package app

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/bmffmeta"
	"github.com/ZahakJ/concord/internal/chunkstore"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/filecrypt"
	"github.com/ZahakJ/concord/internal/store"
)

// Large files: anything over the 25 MiB of the one-piece attachment path
// (attach.go) is sealed in chunks (internal/filecrypt), kept on disk as
// ciphertext (internal/chunkstore), referenced by a v2 file token and pulled
// by the receiver chunk by chunk (filexfer.go).
//
// The page reaches the core over two local endpoints, both opened by a
// ticket the page asks for over RPC: one takes a file's raw body (ingest),
// the other answers byte ranges of a file's plaintext (read; the save and
// playback path). A ticket is 32 random bytes, bound to one file and one
// purpose, and expires; the endpoints answer a wrong, spent or expired
// ticket the same way.
//
// Sending is three steps: BeginFileIngest (the declared size, type and name;
// a ticket), the body to the ingest endpoint (sealed as it arrives under a
// key that lives only in memory, so the staged file is ciphertext too), and
// SendStagedFile (cleaning, then the message). Cleaning runs at send because
// the person may be asked first: a video the cleaner refuses, or a format
// nothing here cleans, is held for "send as it is" as a small file is.

// largeFileMin is the smallest file the large-file path takes: one over the
// one-piece path's ceiling, so no file a peer could already receive goes as
// a token it cannot read. A variable so tests can move it.
var largeFileMin int64 = maxFilePlain + 1

// MaxDirectFileSize is the largest file sent or received directly (design
// decision 2: 8 GiB).
const MaxDirectFileSize int64 = 8 << 30

const (
	// defaultLargeCeiling caps the large-file store unless the person sets
	// another: 20 GiB, or a tenth of the free space if that is less.
	defaultLargeCeiling int64 = 20 << 30
	// diskMargin is left free on the device whatever the ceiling.
	diskMargin int64 = 256 << 20

	ingestTicketTTL = 10 * time.Minute
	readTicketTTL   = time.Hour
	maxTickets      = 256

	settingLargeCeiling = "large_files_ceiling"
)

var (
	errBadTicket = errors.New("app: no such file ticket")
	// ErrNoRoom: the large-file store or the device has no room for a file.
	ErrNoRoom = errors.New("app: not enough room for this file")
	errStaged = errors.New("app: that file is no longer staged; add it again")
)

type ticketKind int

const (
	ticketIngest ticketKind = iota + 1
	ticketRead
)

type fileTicket struct {
	kind    ticketKind
	expires time.Time
	// ingest
	size       int64
	mime, name string
	// read
	channelID string
	tok       filecrypt.Token
}

// stagedFile is a file sealed and not yet sent. Its key exists only here:
// a staged file does not survive the process (sweepLargeFiles).
type stagedFile struct {
	fileID    string
	key       filecrypt.Key
	size      int64
	plainHash filecrypt.ID
	mime      string
	name      string
	head      []byte // the first FileHeadBytes, for routeOf
	cleaned   bool   // already through the cleaner (a retried send)
}

// StagedFile is what the ingest endpoint answers.
type StagedFile struct {
	ID   string `json:"id"`
	Size int64  `json:"size"`
	// Route says what sending will do: "asis" (sent unchanged), "clean"
	// (a video or HEIF picture, cleaned or held at send), "held" (a format
	// nothing here cleans, held for the choice).
	Route string `json:"route"`
}

type openFile struct {
	f    *chunkstore.File
	refs int
}

// largeFiles is the Service's large-file state.
type largeFiles struct {
	cs  *chunkstore.Store
	now func() time.Time

	mu        sync.Mutex
	tickets   map[string]*fileTicket
	staged    map[string]*stagedFile
	open      map[string]*openFile
	downloads map[string]*download
	limiter   *serveLimiter
	hooks     fileTestHooks
}

func newLargeFiles(dir string) (*largeFiles, error) {
	cs, err := chunkstore.Open(dir)
	if err != nil {
		return nil, err
	}
	return &largeFiles{cs: cs, now: time.Now, tickets: map[string]*fileTicket{}, staged: map[string]*stagedFile{},
		open: map[string]*openFile{}, downloads: map[string]*download{}, limiter: newServeLimiter()}, nil
}

var errNoLargeFiles = errors.New("app: large files are not available on this device")

// noFiles reports that the large-file store did not open.
func (s *Service) noFiles() error {
	if s.files == nil {
		return errNoLargeFiles
	}
	return nil
}

func largeFilesDir(dataDir string) string { return filepath.Join(dataDir, "files") }

func randomHandle() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// acquire opens (or shares) the file id, if it is held. Every acquire is
// matched by the returned release; a file in use is never evicted.
func (lf *largeFiles) acquire(id string) (*chunkstore.File, func(), error) {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	o := lf.open[id]
	if o == nil {
		f, err := lf.cs.OpenFile(id)
		if err != nil {
			return nil, nil, err
		}
		o = &openFile{f: f}
		lf.open[id] = o
	}
	o.refs++
	var once sync.Once
	return o.f, func() { once.Do(func() { lf.releaseFile(id, o) }) }, nil
}

func (lf *largeFiles) releaseFile(id string, o *openFile) {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	o.refs--
	if o.refs == 0 && lf.open[id] == o {
		delete(lf.open, id)
		_ = o.f.Close()
	}
}

// busy reports a file in use: open for a transfer or a read, or downloading.
func (lf *largeFiles) busy(id string) bool {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	_, open := lf.open[id]
	_, dl := lf.downloads[id]
	return open || dl
}

// removeFile takes a file off disk (its row is the caller's). A download of
// it stops.
func (lf *largeFiles) removeFile(id string) {
	lf.mu.Lock()
	if d := lf.downloads[id]; d != nil {
		d.cancel()
	}
	if o := lf.open[id]; o != nil {
		delete(lf.open, id)
		_ = o.f.Close()
	}
	lf.mu.Unlock()
	_ = lf.cs.Remove(id)
}

func (lf *largeFiles) addTicket(t *fileTicket) string {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	now := lf.now()
	for k, v := range lf.tickets {
		if now.After(v.expires) {
			delete(lf.tickets, k)
		}
	}
	if len(lf.tickets) >= maxTickets {
		// The oldest goes: a page that asks for this many is not using them.
		var oldest string
		for k, v := range lf.tickets {
			if oldest == "" || v.expires.Before(lf.tickets[oldest].expires) {
				oldest = k
			}
		}
		delete(lf.tickets, oldest)
	}
	h := randomHandle()
	lf.tickets[h] = t
	return h
}

// ticket returns the live ticket h of kind k; take removes it.
func (lf *largeFiles) ticket(h string, k ticketKind, take bool) (*fileTicket, error) {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	t := lf.tickets[h]
	if t == nil || t.kind != k {
		return nil, errBadTicket
	}
	if lf.now().After(t.expires) {
		delete(lf.tickets, h)
		return nil, errBadTicket
	}
	if take {
		delete(lf.tickets, h)
	}
	return t, nil
}

// ---- room ----

// largeCeiling is the large-file store's ceiling.
func (s *Service) largeCeiling() int64 {
	if v, err := s.store.GetSetting(settingLargeCeiling); err == nil && v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	c := defaultLargeCeiling
	if free, ok := freeSpace(s.files.cs.Dir()); ok {
		c = min(c, free/10)
	}
	return c
}

// SetLargeFileCeiling sets the large-file store's ceiling in bytes; 0 goes
// back to the default.
func (s *Service) SetLargeFileCeiling(n int64) error {
	if err := s.noFiles(); err != nil {
		return err
	}
	if n < 0 {
		return fmt.Errorf("app: a ceiling is a size")
	}
	v := ""
	if n > 0 {
		v = strconv.FormatInt(n, 10)
	}
	return s.store.SetSetting(settingLargeCeiling, v)
}

// LargeFileCeiling is the ceiling in force.
func (s *Service) LargeFileCeiling() int64 {
	if s.files == nil {
		return 0
	}
	return s.largeCeiling()
}

func noRoom(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrNoRoom, fmt.Sprintf(format, a...))
}

// checkRoom says whether a file of size bytes could be made room for:
// under the ceiling, and on the device.
func (s *Service) checkRoom(size int64) error {
	if c := s.largeCeiling(); size > c {
		return noRoom("%s is over the %s kept for large files", fmtSize(size), fmtSize(c))
	}
	if free, ok := freeSpace(s.files.cs.Dir()); ok && free < size+diskMargin {
		return noRoom("%s needed, %s free on this device", fmtSize(size), fmtSize(free))
	}
	return nil
}

// makeRoom evicts the least recently used complete files not in use until
// size more bytes fit under the ceiling.
func (s *Service) makeRoom(size int64) error {
	if err := s.checkRoom(size); err != nil {
		return err
	}
	c := s.largeCeiling()
	used, err := s.store.LargeFileBytes()
	if err != nil {
		return err
	}
	if used+size <= c {
		return nil
	}
	cands, err := s.store.LargeFileEvictable(s.files.busy)
	if err != nil {
		return err
	}
	for _, r := range cands {
		if used+size <= c {
			break
		}
		if err := s.store.DeleteLargeFile(r.ID); err != nil {
			return err
		}
		s.files.removeFile(r.ID)
		used -= r.Size
	}
	if used+size > c {
		return noRoom("files in use fill the %s kept for large files", fmtSize(c))
	}
	return nil
}

func fmtSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}

// ---- ingest and send ----

// BeginFileIngest opens the ingest endpoint for one file of size bytes,
// returning its ticket.
func (s *Service) BeginFileIngest(size int64, mimeType, name string) (string, error) {
	if err := s.noFiles(); err != nil {
		return "", err
	}
	if size < largeFileMin || size > MaxDirectFileSize {
		return "", fmt.Errorf("app: a large file is %s to %s", fmtSize(largeFileMin), fmtSize(MaxDirectFileSize))
	}
	if len(mimeType) > filecrypt.MaxMimeLen || !mimeRe.MatchString(mimeType) {
		return "", fmt.Errorf("app: bad file type")
	}
	if len(name) > filecrypt.MaxNameLen {
		return "", fmt.Errorf("app: file name too long")
	}
	if err := s.checkRoom(size); err != nil {
		return "", err
	}
	return s.files.addTicket(&fileTicket{kind: ticketIngest, expires: s.files.now().Add(ingestTicketTTL),
		size: size, mime: mimeType, name: name}), nil
}

// headWriter keeps the first FileHeadBytes written through it.
type headWriter struct {
	w    io.Writer
	head []byte
}

func (h *headWriter) Write(p []byte) (int, error) {
	if room := FileHeadBytes - len(h.head); room > 0 {
		h.head = append(h.head, p[:min(room, len(p))]...)
	}
	return h.w.Write(p)
}

// sealInto seals exactly size bytes from r under a fresh key into a new file,
// returning the staged file (its row is added, as staged).
func (s *Service) sealInto(r io.Reader, size int64) (*stagedFile, error) {
	key, err := filecrypt.NewKey()
	if err != nil {
		return nil, err
	}
	sg, err := s.files.cs.NewStaging()
	if err != nil {
		return nil, err
	}
	defer sg.Abandon()
	sealer, err := filecrypt.NewSealer(key, size, sg.Append)
	if err != nil {
		return nil, err
	}
	hw := &headWriter{w: sealer}
	n, err := io.CopyBuffer(hw, io.LimitReader(r, size+1), make([]byte, 256<<10))
	if err != nil {
		return nil, err
	}
	if n != size {
		return nil, fmt.Errorf("app: file is %d bytes, %d were declared", n, size)
	}
	m, ph, err := sealer.Close()
	if err != nil {
		return nil, err
	}
	f, err := sg.Commit(m)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	id := chunkstore.IDString(m.ID())
	if err := s.store.AddLargeFile(store.LargeFileRow{ID: id, Size: size, Chunks: m.Chunks(), Have: m.Chunks(),
		State: store.LargeFileStaged, Role: store.LargeFileSent}); err != nil {
		_ = s.files.cs.Remove(id)
		return nil, err
	}
	return &stagedFile{fileID: id, key: key, size: size, plainHash: ph, head: hw.head}, nil
}

// IngestFile takes the body of the file the ticket was opened for, sealing
// it as it arrives.
func (s *Service) IngestFile(ticket string, body io.Reader) (StagedFile, error) {
	if err := s.noFiles(); err != nil {
		return StagedFile{}, err
	}
	t, err := s.files.ticket(ticket, ticketIngest, true)
	if err != nil {
		return StagedFile{}, err
	}
	if err := s.makeRoom(t.size); err != nil {
		return StagedFile{}, err
	}
	st, err := s.sealInto(body, t.size)
	if err != nil {
		return StagedFile{}, err
	}
	st.mime, st.name = t.mime, t.name
	h := randomHandle()
	s.files.mu.Lock()
	s.files.staged[h] = st
	s.files.mu.Unlock()
	route := "asis"
	switch routeOf(st.head) {
	case routeMedia:
		route = "clean"
	case routePicture, routeHeldPicture, routeHeldVideo:
		route = "held"
	}
	return StagedFile{ID: h, Size: st.size, Route: route}, nil
}

// DiscardStagedFile drops a staged file the person did not send.
func (s *Service) DiscardStagedFile(id string) {
	if s.files == nil {
		return
	}
	s.files.mu.Lock()
	st := s.files.staged[id]
	delete(s.files.staged, id)
	s.files.mu.Unlock()
	if st != nil {
		_ = s.store.DeleteLargeFile(st.fileID)
		s.files.removeFile(st.fileID)
	}
}

func parseSendMode(mode string) (sendMode, error) {
	switch mode {
	case "", "clean":
		return sendClean, nil
	case "asis":
		return sendAsIs, nil
	case "droptext":
		return sendDropText, nil
	}
	return 0, fmt.Errorf("app: unknown send mode %q", mode)
}

// SendStagedFile cleans a staged file as SendFile would clean a small one
// (or refuses it with the same markers) and sends its v2 token. mode is
// "clean", "asis" or "droptext"; sendID as in SendFile.
func (s *Service) SendStagedFile(channelID, stagedID, mode, text, replyTo, dir, sendID string) (domain.Message, error) {
	md, err := parseSendMode(mode)
	if err != nil {
		return domain.Message{}, err
	}
	if err := s.noFiles(); err != nil {
		return domain.Message{}, err
	}
	return s.sendOnceAs(channelID, sendID, func(id string) (domain.Message, error) {
		s.files.mu.Lock()
		st := s.files.staged[stagedID]
		s.files.mu.Unlock()
		if st == nil {
			return domain.Message{}, errStaged
		}
		if err := s.finishStaged(st, md); err != nil {
			return domain.Message{}, err
		}
		tok := filecrypt.Token{Size: st.size, Key: st.key, PlainHash: st.plainHash, Mime: st.mime, Name: st.name}
		if _, err := hex.Decode(tok.FileID[:], []byte(st.fileID)); err != nil {
			return domain.Message{}, err
		}
		msg, err := s.sendCore(channelID, withText(tok.String(), text), "", replyTo, "", dir, nil, true, id)
		if err != nil {
			return msg, err
		}
		_ = s.store.MarkLargeFileSent(st.fileID)
		s.files.mu.Lock()
		delete(s.files.staged, stagedID)
		s.files.mu.Unlock()
		return msg, nil
	})
}

// finishStaged applies the cleaning rules of prepareFile to a staged file,
// replacing it with its cleaned copy where one is made.
func (s *Service) finishStaged(st *stagedFile, md sendMode) error {
	if st.cleaned {
		return nil
	}
	asIs := md == sendAsIs
	switch routeOf(st.head) {
	case routePicture, routeHeldPicture:
		// No streaming cleaner for pictures: one this large is held.
		if !asIs {
			return fmt.Errorf("app: the %sphoto, so it would be sent as it is", MediaAsIsMarker)
		}
	case routeHeldVideo:
		if !asIs {
			return fmt.Errorf("app: the %svideo, so it would be sent as it is", MediaAsIsMarker)
		}
	case routeMedia:
		f, release, err := s.files.acquire(st.fileID)
		if err != nil {
			return err
		}
		pr := f.PlainReader(st.key.Derive(), st.size, nil)
		pl, kind, perr := bmffmeta.PlanWith(pr, st.size, bmffmeta.Options{DropText: md == sendDropText})
		switch {
		case perr == nil:
		case asIs:
			release()
			st.cleaned = true
			return nil
		case errors.Is(perr, bmffmeta.ErrTextTracks):
			release()
			return fmt.Errorf("app: this %s, which can hold location", MediaTextMarker)
		default:
			release()
			return fmt.Errorf("app: the %s%s, so it would be sent as it is", MediaAsIsMarker, mediaNoun(kind))
		}
		if err := s.makeRoom(pl.Size()); err != nil {
			release()
			return err
		}
		pr2, pw := io.Pipe()
		wrote := make(chan struct{})
		go func() {
			defer close(wrote)
			_, err := pl.WriteTo(pw)
			pw.CloseWithError(err)
		}()
		clean, err := s.sealInto(pr2, pl.Size())
		_ = pr2.CloseWithError(errors.New("app: cleaning stopped"))
		<-wrote
		release()
		if err != nil {
			return err
		}
		old := st.fileID
		st.fileID, st.key, st.size, st.plainHash = clean.fileID, clean.key, clean.size, clean.plainHash
		_ = s.store.DeleteLargeFile(old)
		s.files.removeFile(old)
	}
	st.cleaned = true
	return nil
}

// ---- read ----

// FileReadTicket opens the read endpoint for the large file token names, a
// token in a message this device holds in channelID.
func (s *Service) FileReadTicket(channelID, token string) (string, error) {
	if err := s.noFiles(); err != nil {
		return "", err
	}
	tok, err := filecrypt.ParseToken(token)
	if err != nil {
		return "", err
	}
	id := chunkstore.IDString(tok.FileID)
	if s.store.BlobBanned(id) {
		return "", errNotFound
	}
	if !s.holdsToken(channelID, id, token) {
		return "", fmt.Errorf("app: no message here carries that file")
	}
	return s.files.addTicket(&fileTicket{kind: ticketRead, expires: s.files.now().Add(readTicketTTL), channelID: channelID, tok: tok}), nil
}

// holdsToken reports whether a message held in channelID, not deleted,
// carries token.
func (s *Service) holdsToken(channelID, id, token string) bool {
	ids, err := s.store.MessagesNamingBlob(id, 32)
	if err != nil {
		return false
	}
	for _, mid := range ids {
		m, ok, err := s.store.MessageByID(mid)
		if err == nil && ok && !m.Deleted && m.ChannelID == channelID && strings.Contains(m.Content, token) {
			return true
		}
	}
	return false
}

// inlineTypes are the types the read endpoint lets a page render: media the
// renderer plays or draws and that cannot carry script.
func inlineType(t string) bool {
	t = strings.ToLower(t)
	switch {
	case strings.HasPrefix(t, "video/"), strings.HasPrefix(t, "audio/"):
		return true
	}
	switch t {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif":
		return true
	}
	return false
}

// ServeFileRead answers GET /files/read?t=<ticket>: the plaintext of the
// ticket's file, with byte ranges. A chunk not yet on this device is fetched
// first (filexfer.go). The caller (httpapi) has checked the request's
// origin and host.
func (s *Service) ServeFileRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if s.files == nil {
		http.NotFound(w, r)
		return
	}
	t, err := s.files.ticket(r.URL.Query().Get("t"), ticketRead, false)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	id := chunkstore.IDString(t.tok.FileID)
	f, release, err := s.files.acquire(id)
	if err != nil {
		// Not here yet: pull it, then serve as it arrives.
		d, derr := s.startDownload(t.channelID, t.tok)
		if derr != nil {
			http.Error(w, derr.Error(), http.StatusNotFound)
			return
		}
		if err := d.waitReady(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if f, release, err = s.files.acquire(id); err != nil {
			http.NotFound(w, r)
			return
		}
	}
	defer release()
	s.store.TouchLargeFile(id)
	fetch := func(i int64) error { return s.needChunk(r.Context(), t.channelID, t.tok, i) }
	pr := f.PlainReader(t.tok.Key.Derive(), t.tok.Size, fetch)
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	if inlineType(t.tok.Mime) {
		h.Set("Content-Type", t.tok.Mime)
		h.Set("Content-Disposition", "inline")
	} else {
		h.Set("Content-Type", "application/octet-stream")
		disp := mime.FormatMediaType("attachment", map[string]string{"filename": t.tok.Name})
		if disp == "" || t.tok.Name == "" {
			disp = "attachment"
		}
		h.Set("Content-Disposition", disp)
	}
	http.ServeContent(w, r, "", time.Time{}, io.NewSectionReader(pr, 0, t.tok.Size))
}

// ServeFileIngest answers POST /files/ingest?t=<ticket>: the file's raw body.
// The caller (httpapi) has checked the request's origin, host and token.
func (s *Service) ServeFileIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	st, err := s.IngestFile(r.URL.Query().Get("t"), r.Body)
	switch {
	case errors.Is(err, errBadTicket):
		http.NotFound(w, r)
		return
	case errors.Is(err, ErrNoRoom):
		http.Error(w, err.Error(), http.StatusInsufficientStorage)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"id":%q,"size":%d,"route":%q}`, st.ID, st.Size, st.Route)
}

// ---- lifecycle ----

// sweepLargeFiles runs at start: a staged file's key died with the process
// that staged it, so it goes; a row whose chunks are not on disk goes; what
// is on disk without a row goes. A partial file's count is taken from its
// bitmap.
func (s *Service) sweepLargeFiles() {
	if s.files == nil {
		return
	}
	rows, err := s.store.LargeFiles()
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, r := range rows {
		if r.State == store.LargeFileStaged {
			_ = s.store.DeleteLargeFile(r.ID)
			continue
		}
		f, err := s.files.cs.OpenFile(r.ID)
		if err != nil {
			_ = s.store.DeleteLargeFile(r.ID)
			continue
		}
		if have := f.HaveCount(); have != r.Have {
			_ = s.store.SetLargeFileHave(r.ID, have)
		}
		_ = f.Close()
		keep[r.ID] = true
	}
	if n := s.files.cs.Sweep(func(id string) bool { return keep[id] }); n > 0 {
		log.Printf("concord/app: removed %d large files no longer referenced", n)
	}
}

// closeLargeFiles stops downloads and closes open files.
func (s *Service) closeLargeFiles() {
	if s.files == nil {
		return
	}
	s.files.mu.Lock()
	ds := make([]*download, 0, len(s.files.downloads))
	for _, d := range s.files.downloads {
		ds = append(ds, d)
	}
	s.files.mu.Unlock()
	for _, d := range ds {
		d.cancel()
		<-d.done
	}
	s.files.mu.Lock()
	for id, o := range s.files.open {
		_ = o.f.Close()
		delete(s.files.open, id)
	}
	s.files.mu.Unlock()
}

// removeReleasedFiles takes the chunks of released large files off disk.
func (s *Service) removeReleasedFiles(ids []string) {
	if s.files == nil {
		return
	}
	for _, id := range ids {
		s.files.removeFile(id)
	}
}
