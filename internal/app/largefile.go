package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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
	// askedReserve is left free when a file the person asked for (one they
	// send, or tapped to fetch) is larger than the ceiling: such a file may
	// go past the ceiling, but never takes the device's last 2 GiB.
	askedReserve int64 = 2 << 30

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
	shared     bool // BeginSharedFileIngest: no tap; held to the ceiling
	// read
	channelID string
	tok       filecrypt.Token
	token     string // as the message carries it, re-checked per request
}

// stagedFile is a file sealed and not yet sent. Its key exists only here:
// a staged file does not survive the process (sweepLargeFiles).
type stagedFile struct {
	mu        sync.Mutex // held through a send: one staged file, one message
	sent      bool
	fileID    string
	key       filecrypt.Key
	size      int64
	plainHash filecrypt.ID
	mime      string
	name      string
	head      []byte // the first FileHeadBytes, for routeOf
	cleaned   bool   // already through the cleaner (a retried send)
	// cleanRoom holds the room its clean copy will take, from the ingest
	// until the cleaner runs or the file goes (dropCleanRoom).
	cleanRoom func()
}

// dropCleanRoom lets go of the room held for the clean copy.
func (st *stagedFile) dropCleanRoom() {
	if st.cleanRoom != nil {
		st.cleanRoom()
		st.cleanRoom = nil
	}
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

	// roomMu orders every check for room with the row or reservation that
	// takes it; reserved is the sealed size of the files being written
	// that have no row yet (ingests, cleaned copies, a download's start).
	roomMu   sync.Mutex
	reserved int64
	// reservedUnasked and reservedShared: the parts of reserved that pulls
	// nobody asked for, and files shared in with no tap, are writing
	// (roomReq). askedIn: the files made room for as asked this session.
	reservedUnasked int64
	reservedShared  int64
	askedIn         map[string]bool

	// tapped: the files the person tapped to fetch, until they are whole or
	// removed. A resume that is not a tap (the card going on once the
	// sender is back, a read) still counts as asked for these.
	tapped map[string]bool

	// paused are the downloads stopped by the person; lastErr why the last
	// download of a file ended, if not by a pause or completion.
	paused  map[string]bool
	lastErr map[string]string
	uploads map[string]*upload
}

// upload is what this device has served of one file this session.
type upload struct {
	name    string
	size    int64
	chunks  int64
	sent    int64     // bytes served
	last    time.Time // the last chunk served
	byAcct  map[string]map[int64]bool
	started time.Time
}

func newLargeFiles(dir string) (*largeFiles, error) {
	cs, err := chunkstore.Open(dir)
	if err != nil {
		return nil, err
	}
	return &largeFiles{cs: cs, now: time.Now, tickets: map[string]*fileTicket{}, staged: map[string]*stagedFile{},
		open: map[string]*openFile{}, downloads: map[string]*download{}, limiter: newServeLimiter(),
		paused: map[string]bool{}, lastErr: map[string]string{}, uploads: map[string]*upload{},
		askedIn: map[string]bool{}, tapped: map[string]bool{}}, nil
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

// evictIfIdle takes file id off disk unless it is in use, in one step: a
// read cannot open it between the check and the removal.
func (lf *largeFiles) evictIfIdle(id string) bool {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	if _, open := lf.open[id]; open {
		return false
	}
	if _, dl := lf.downloads[id]; dl {
		return false
	}
	_ = lf.cs.Remove(id)
	return true
}

// dropTickets forgets every ticket (App Lock engaged).
func (lf *largeFiles) dropTickets() {
	lf.mu.Lock()
	clear(lf.tickets)
	lf.mu.Unlock()
}

// readTicketFor returns the live read ticket for token in channelID, if
// there is one.
func (lf *largeFiles) readTicketFor(channelID, token string) string {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	now := lf.now()
	for h, t := range lf.tickets {
		if t.kind == ticketRead && t.channelID == channelID && t.token == token && now.Add(readTicketTTL/2).Before(t.expires) {
			return h
		}
	}
	return ""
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
	if free, ok := freeSpaceOf(s.files.cs.Dir()); ok {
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

// freeSpaceOf is freeSpace; a variable so tests can set what the disk has.
var freeSpaceOf = freeSpace

// sealedSize is what a file of size bytes takes on disk: its chunks sealed,
// a whole chunk however little of it the file fills.
func sealedSize(size int64) int64 { return filecrypt.NumChunks(size) * filecrypt.SealedChunkSize }

// roomReq is one request for room in the large-file store.
//
// asked: the person asked for the file (their own send, or a download they
// tapped). Such a file may go past the store's ceiling, as long as the
// device keeps askedReserve free beside it. A file nobody asked for (a
// read that reaches a file not here, a bot's download) stays within the
// ceiling, and against the ceiling counts only what nobody asked for: one
// big file of the person's own does not shut out every later pull.
//
// shared: a file another app shared in, sealed with no tap inside Concord
// (BeginSharedFileIngest). Every staged file, and what shared ingests are
// writing, counts against the ceiling for it: another app cannot fill the
// store past it without the person.
//
// id: the file a download makes room for; one made room for as asked is
// remembered as such (askedIn), so it does not count against later pulls
// nobody asked for.
type roomReq struct {
	size   int64
	asked  bool
	shared bool
	id     string
}

// checkRoom says whether a file of size bytes could be made room for now:
// under the ceiling, and on the device beside what is already promised.
// Nothing is reserved (see reserveRoom). asked: see roomReq.
func (s *Service) checkRoom(size int64, asked bool) error {
	s.files.roomMu.Lock()
	defer s.files.roomMu.Unlock()
	return s.roomOnDisk(sealedSize(size), asked)
}

// roomOnDisk says whether need more bytes fit within the ceiling and on the
// device, counting the unfetched rest of partial files and the files being
// written as taken. For a caller holding roomMu. The free space is read
// now, when the bytes are about to be written, not when the file was
// offered.
func (s *Service) roomOnDisk(need int64, asked bool) error {
	c := s.largeCeiling()
	if need > c && !asked {
		return noRoom("%s is over the %s kept for large files", fmtSize(need), fmtSize(c))
	}
	avail, ok, err := s.availLocked()
	if err != nil {
		return err
	}
	if !ok {
		// The device cannot say what it has free: nothing goes past the
		// ceiling, where only the free space bounds a file.
		if need > c {
			return noRoom("%s is over the %s kept for large files, and this device cannot say how much it has free", fmtSize(need), fmtSize(c))
		}
		return nil
	}
	margin := diskMargin
	fixed, err := s.unevictableLocked()
	if err != nil {
		return err
	}
	if asked && fixed+need > c {
		// Past the ceiling (the file is larger, or the store is full of
		// files nothing can evict): it keeps askedReserve free, and may
		// count what evicting idle received files would free (reserve).
		margin = askedReserve
		if used, err := s.store.LargeFileBytes(); err == nil {
			avail += max(0, used+s.files.reserved-fixed)
		}
	}
	if avail < need+margin {
		return noRoom("%s needed, %s free on this device (%s is kept free)", fmtSize(need), fmtSize(max(0, avail-margin)), fmtSize(margin))
	}
	return nil
}

// availLocked is the device's free space less what partial files and files
// being written will still take; ok is false when the device cannot say.
// For a caller holding roomMu.
func (s *Service) availLocked() (int64, bool, error) {
	free, ok := freeSpaceOf(s.files.cs.Dir())
	if !ok {
		return 0, false, nil
	}
	pending, err := s.store.LargeFilePending()
	if err != nil {
		return 0, false, err
	}
	return free - pending - s.files.reserved, true, nil
}

// unevictableLocked is what the store holds that eviction cannot free:
// everything but idle received files, and the rooms being written. For a
// caller holding roomMu.
func (s *Service) unevictableLocked() (int64, error) {
	used, err := s.store.LargeFileBytes()
	if err != nil {
		return 0, err
	}
	cands, err := s.store.LargeFileEvictable(s.files.busy)
	if err != nil {
		return 0, err
	}
	for _, r := range cands {
		used -= r.Chunks * filecrypt.SealedChunkSize
	}
	return max(0, used) + s.files.reserved, nil
}

// unaskedLocked is what counts against the ceiling for a pull nobody asked
// for: the received files not made room for as asked, and the rooms such
// pulls are writing. A file of the person's own, or one they tapped for, is
// left out (roomReq). For a caller holding roomMu.
func (s *Service) unaskedLocked() (int64, error) {
	rows, err := s.store.LargeFiles()
	if err != nil {
		return 0, err
	}
	var n int64
	for _, r := range rows {
		if r.Role == store.LargeFileReceived && !s.files.askedIn[r.ID] {
			n += r.Chunks * filecrypt.SealedChunkSize
		}
	}
	return n + s.files.reservedUnasked, nil
}

// sharedLocked is what counts against the ceiling for a file shared in
// with no tap: every staged file, and what shared ingests are writing. For
// a caller holding roomMu.
func (s *Service) sharedLocked() (int64, error) {
	rows, err := s.store.LargeFiles()
	if err != nil {
		return 0, err
	}
	var n int64
	for _, r := range rows {
		if r.State == store.LargeFileStaged {
			n += r.Chunks * filecrypt.SealedChunkSize
		}
	}
	return n + s.files.reservedShared, nil
}

// SharedIngestRoom is how large a file another app may still share in
// without a tap inside Concord: the ceiling less every staged file and the
// shared ingests in progress, in plain bytes. Past it, a share waits for
// the person's tap (BeginFileIngest).
func (s *Service) SharedIngestRoom() int64 {
	if s.files == nil {
		return 0
	}
	s.files.roomMu.Lock()
	defer s.files.roomMu.Unlock()
	used, err := s.sharedLocked()
	if err != nil {
		return 0
	}
	return plainFor(s.largeCeiling() - used)
}

// ErrNeedsTap: a file shared in from another app is over what may be
// sealed without the person's tap (SharedIngestRoom).
var ErrNeedsTap = errors.New("app: this shared file needs a tap to be added")

// LargeFileLimit is the largest file this device could send now, whatever
// it is: the video figure of LargeFileLimits, never more than the device
// can take for any file.
func (s *Service) LargeFileLimit() int64 {
	if s.files == nil {
		return 0
	}
	s.files.roomMu.Lock()
	defer s.files.roomMu.Unlock()
	return s.limitLocked(2)
}

// LargeFileLimits is how large a file this device could send now, in plain
// bytes: Any for a file that is on disk once while it is sent, Video for a
// video or audio container the cleaner rewrites, which is on disk twice
// until its clean copy replaces it (finishStaged, cleanedTwice).
type LargeFileLimits struct {
	Any   int64 `json:"any"`
	Video int64 `json:"video"`
}

// LargeFileLimits answers both figures at once. Each is what the store's
// room lets in under the ceiling, or, past it, what the device holds
// beside askedReserve, never over MaxDirectFileSize: the page shows them
// where it says how large a file can be, so neither number is more than
// BeginFileIngest would take.
func (s *Service) LargeFileLimits() LargeFileLimits {
	if s.files == nil {
		return LargeFileLimits{}
	}
	s.files.roomMu.Lock()
	defer s.files.roomMu.Unlock()
	return LargeFileLimits{Any: s.limitLocked(1), Video: s.limitLocked(2)}
}

// limitLocked is the largest file that fits now when it is on disk copies
// times. For a caller holding roomMu.
func (s *Service) limitLocked(copies int64) int64 {
	c := s.largeCeiling()
	fixed, err := s.unevictableLocked()
	if err != nil {
		fixed = c
	}
	avail, ok, err := s.availLocked()
	if err != nil {
		return plainFor(max(0, c-fixed) / copies)
	}
	if !ok {
		// Unknown free space: nothing past the ceiling (roomOnDisk).
		return min(MaxDirectFileSize, plainFor(max(0, c-fixed)/copies))
	}
	// The file's copies fit under the ceiling with the small margin, or
	// beside the reserve.
	in := min(c-fixed, avail-diskMargin) / copies
	past := (avail - askedReserve) / copies
	return min(MaxDirectFileSize, plainFor(max(in, past)))
}

// cleanedTwice says whether a file of this type may be on disk twice while
// it is sent: a video or audio container the cleaner rewrites.
func cleanedTwice(mimeType string) bool {
	return strings.HasPrefix(mimeType, "video/") || mimeType == "audio/mp4" || mimeType == "audio/x-m4a"
}

// plainFor is the largest plain size whose sealed form fits in sealed bytes.
func plainFor(sealed int64) int64 {
	if sealed <= 0 {
		return 0
	}
	n := sealed / filecrypt.SealedChunkSize
	return n * filecrypt.ChunkSize
}

// roomToResume says whether the rest of a partial file of size bytes may be
// written now: the device keeps diskMargin free beside it, or askedReserve
// for a file over the ceiling (roomOnDisk). The rest is already counted as
// pending.
func (s *Service) roomToResume(size int64) error {
	s.files.roomMu.Lock()
	defer s.files.roomMu.Unlock()
	over := sealedSize(size) > s.largeCeiling()
	avail, ok, err := s.availLocked()
	if err != nil {
		return err
	}
	if !ok {
		if over {
			return noRoom("this file is over the space kept for large files, and this device cannot say how much it has free")
		}
		return nil
	}
	margin := diskMargin
	if over {
		margin = askedReserve
	}
	if avail < margin {
		return noRoom("the rest of this file would leave under %s free on this device", fmtSize(margin))
	}
	return nil
}

// reserveRoom makes room for a file of size bytes and holds it until the
// returned release, by which time the file's row (which counts it from
// then on) is in or the file is abandoned.
func (s *Service) reserveRoom(size int64, asked bool) (func(), error) {
	return s.reserve(roomReq{size: size, asked: asked})
}

// reserve makes room for r and holds it until the returned release. Within
// the ceiling it evicts the least recently used files this device received
// and nothing is using, as needed to stay under it. A file the person asked
// for that cannot fit under the ceiling (it is larger, or the store is full
// of files nothing can evict) goes past it beside askedReserve, evicting
// only as far as that reserve needs. Check, eviction and reservation are
// one step, so two files cannot both be let into the same room.
func (s *Service) reserve(r roomReq) (func(), error) {
	lf := s.files
	lf.roomMu.Lock()
	defer lf.roomMu.Unlock()
	need := sealedSize(r.size)
	if err := s.roomOnDisk(need, r.asked); err != nil {
		return nil, err
	}
	c := s.largeCeiling()
	if r.shared {
		used, err := s.sharedLocked()
		if err != nil {
			return nil, err
		}
		if used+need > c {
			return nil, ErrNeedsTap
		}
	}
	fixed, err := s.unevictableLocked()
	if err != nil {
		return nil, err
	}
	cands, err := s.store.LargeFileEvictable(lf.busy)
	if err != nil {
		return nil, err
	}
	evict := func(id string) (bool, error) {
		if !lf.evictIfIdle(id) {
			return false, nil
		}
		if err := s.store.DeleteLargeFile(id); err != nil {
			return false, err
		}
		delete(lf.askedIn, id)
		return true, nil
	}
	switch {
	case r.asked && fixed+need > c:
		// Past the ceiling: only beside the reserve, evicting no more than
		// that needs.
		avail, ok, err := s.availLocked()
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, noRoom("%s does not fit in the %s kept for large files, and this device cannot say how much it has free", fmtSize(need), fmtSize(c))
		}
		for _, row := range cands {
			if avail >= need+askedReserve {
				break
			}
			gone, err := evict(row.ID)
			if err != nil {
				return nil, err
			}
			if gone {
				avail += row.Chunks * filecrypt.SealedChunkSize
			}
		}
		if avail < need+askedReserve {
			return nil, noRoom("%s needed, %s free on this device (%s is kept free)", fmtSize(need), fmtSize(max(0, avail-askedReserve)), fmtSize(askedReserve))
		}
	default:
		var used int64
		if r.asked {
			if used, err = s.store.LargeFileBytes(); err != nil {
				return nil, err
			}
			used += lf.reserved
		} else if used, err = s.unaskedLocked(); err != nil {
			return nil, err
		}
		for _, row := range cands {
			if used+need <= c {
				break
			}
			// A pull nobody asked for counts only such files: evicting a
			// tapped one would not make it room.
			if !r.asked && lf.askedIn[row.ID] {
				continue
			}
			gone, err := evict(row.ID)
			if err != nil {
				return nil, err
			}
			if gone {
				used -= row.Chunks * filecrypt.SealedChunkSize
			}
		}
		if used+need > c {
			return nil, noRoom("files in use or sent from here fill the %s kept for large files", fmtSize(c))
		}
	}
	if r.asked && r.id != "" {
		lf.askedIn[r.id] = true
	}
	lf.reserved += need
	if !r.asked {
		lf.reservedUnasked += need
	}
	if r.shared {
		lf.reservedShared += need
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			lf.roomMu.Lock()
			lf.reserved -= need
			if !r.asked {
				lf.reservedUnasked -= need
			}
			if r.shared {
				lf.reservedShared -= need
			}
			lf.roomMu.Unlock()
		})
	}, nil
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
	return s.beginIngest(size, mimeType, name, false)
}

// BeginSharedFileIngest is BeginFileIngest for a file another app shared in,
// sealed with no tap inside Concord: it is held to the store's ceiling,
// counting every staged file (SharedIngestRoom), and refused with
// ErrNeedsTap past it, when the person's tap (BeginFileIngest) is needed.
func (s *Service) BeginSharedFileIngest(size int64, mimeType, name string) (string, error) {
	return s.beginIngest(size, mimeType, name, true)
}

func (s *Service) beginIngest(size int64, mimeType, name string, shared bool) (string, error) {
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
	// The person's own file: it may pass the ceiling (roomOnDisk). A video
	// is on disk twice before it goes, the original and its clean copy, so
	// both must fit now rather than fail after the whole file is in.
	need := size
	if cleanedTwice(mimeType) {
		need = 2 * size
	}
	if shared {
		s.files.roomMu.Lock()
		used, err := s.sharedLocked()
		over := err == nil && used+sealedSize(need) > s.largeCeiling()
		s.files.roomMu.Unlock()
		if err != nil {
			return "", err
		}
		if over {
			return "", ErrNeedsTap
		}
	}
	if err := s.checkRoom(need, true); err != nil {
		return "", err
	}
	return s.files.addTicket(&fileTicket{kind: ticketIngest, expires: s.files.now().Add(ingestTicketTTL),
		size: size, mime: mimeType, name: name, shared: shared}), nil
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
	release, err := s.reserve(roomReq{size: t.size, asked: true, shared: t.shared})
	if err != nil {
		return StagedFile{}, err
	}
	// A video is on disk twice before it goes: the room for its clean copy
	// is held from now, not found (or not) after the whole file is in.
	var cleanRoom func()
	if cleanedTwice(t.mime) {
		if cleanRoom, err = s.reserve(roomReq{size: t.size, asked: true, shared: t.shared}); err != nil {
			release()
			return StagedFile{}, err
		}
	}
	st, err := s.sealInto(body, t.size)
	release()
	if err != nil {
		if cleanRoom != nil {
			cleanRoom()
		}
		return StagedFile{}, err
	}
	st.mime, st.name, st.cleanRoom = t.mime, t.name, cleanRoom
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
		st.mu.Lock()
		st.dropCleanRoom()
		st.mu.Unlock()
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
	return s.sendFilesOnce(channelID, sendID, func(id string) (domain.Message, error) {
		s.files.mu.Lock()
		st := s.files.staged[stagedID]
		s.files.mu.Unlock()
		if st == nil {
			return domain.Message{}, errStaged
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.sent {
			return domain.Message{}, errStaged
		}
		if err := s.finishStaged(st, md); err != nil {
			return domain.Message{}, err
		}
		tok := filecrypt.Token{Size: st.size, Key: st.key, PlainHash: st.plainHash, Mime: st.mime, Name: st.name}
		if _, err := hex.Decode(tok.FileID[:], []byte(st.fileID)); err != nil {
			return domain.Message{}, err
		}
		// The token, then the line a build that does not know it shows
		// (new builds drop it), then the caption.
		body := withText(tok.String()+"\n"+LargeFileFallbackLine, text)
		msg, err := s.sendCore(channelID, body, "", replyTo, "", dir, nil, true, id)
		if err != nil {
			return msg, err
		}
		st.sent = true
		if err := s.store.MarkLargeFileSent(st.fileID); err != nil {
			// The message is out; the next start finds it names this file
			// and keeps it as sent (store.PromoteNamedStaged).
			log.Printf("concord/app: large file sent, its state not saved: %v", err)
		}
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
		st.dropCleanRoom()
		return nil
	}
	// The room held since the ingest is handed over to the clean copy's own
	// reservation below, or let go if no copy is made.
	defer st.dropCleanRoom()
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
		st.dropCleanRoom()
		unreserve, err := s.reserveRoom(pl.Size(), true)
		if err != nil {
			release()
			return err
		}
		defer unreserve()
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

// LargeFileFallbackLine follows a v2 token in its message: what a build
// that predates the token shows under it (design section 5, old peers).
const LargeFileFallbackLine = "Large file. Update Concord to open it."

// ---- read ----

// FileReadTicket opens the read endpoint for the large file token names, a
// token in a message this device holds in channelID.
func (s *Service) FileReadTicket(channelID, token string) (string, error) {
	if err := s.noFiles(); err != nil {
		return "", err
	}
	tok, err := parseUsableToken(token)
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
	if h := s.files.readTicketFor(channelID, token); h != "" {
		return h, nil
	}
	return s.files.addTicket(&fileTicket{kind: ticketRead, expires: s.files.now().Add(readTicketTTL), channelID: channelID,
		tok: tok, token: token}), nil
}

// errNewerConcord: a token this build parses but cannot use.
var errNewerConcord = errors.New("app: this file needs a newer Concord")

// parseUsableToken parses a v2 token and refuses one this build cannot
// open: one with the reserved post-quantum share, whose key is not K alone.
func parseUsableToken(token string) (filecrypt.Token, error) {
	tok, err := filecrypt.ParseToken(token)
	if err != nil {
		return tok, err
	}
	if len(tok.Extras.PQ) > 0 {
		return tok, errNewerConcord
	}
	return tok, nil
}

// holdsTokenWindow is how many messages naming one file holdsToken reads.
// Message bodies are encrypted at rest, so the token cannot be matched in
// the query; the bound keeps a member's spam of the same file id (each a
// message the channel sees) from hiding the real one in all but a flood
// of a thousand, at worst a thousand small decryptions a check.
const holdsTokenWindow = 1024

// holdsToken reports whether a message held in channelID, not deleted,
// carries token.
func (s *Service) holdsToken(channelID, id, token string) bool {
	ids, err := s.store.MessagesNamingBlobIn(id, channelID, holdsTokenWindow)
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

// inlineTypes are the types the read endpoint lets a page render: media
// the renderer plays or draws, as a list. A prefix match would take a
// playlist (audio/mpegurl), which a player with native HLS resolves by
// fetching the addresses inside it.
var inlineTypes = map[string]bool{
	"video/mp4": true, "video/webm": true, "video/quicktime": true,
	"audio/mpeg": true, "audio/mp4": true, "audio/ogg": true, "audio/webm": true, "audio/wav": true,
	"audio/flac": true, "audio/aac": true,
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/avif": true,
}

func inlineType(t string) bool { return inlineTypes[strings.ToLower(t)] }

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
	// The ticket stands only while its message does: a delete on a device
	// that keeps the body, or a ban, ends it.
	if s.store.BlobBanned(id) || !s.holdsToken(t.channelID, id, t.token) {
		http.NotFound(w, r)
		return
	}
	f, release, err := s.files.acquire(id)
	if err != nil {
		// Not here yet: pull it, then serve as it arrives.
		// A read is not a tap: a file not here yet is pulled within the
		// ceiling only, unless the person already tapped for it
		// (startDownload; accepted, the reserve still holds).
		d, derr := s.startDownload(t.channelID, t.tok, false)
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
	// A staged file a held message names was sent; only its state update
	// failed. (The message was indexed when saved, so this needs no
	// backfill.)
	_, _ = s.store.PromoteNamedStaged()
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

// DropFileTickets forgets every read and ingest ticket: App Lock engaged,
// and a page that unlocks again asks anew.
func (s *Service) DropFileTickets() {
	if s.files != nil {
		s.files.dropTickets()
	}
}

// reapOrphanFiles removes the large files no held, undeleted message names
// and no scheduled send names (store.OrphanLargeFiles): what a channel or
// guild removed, retention, a delete on a device that keeps the body, or a
// delete in the launch window before the blob index was complete left. It
// does nothing until the index is complete; the launch runs it once it is.
func (s *Service) reapOrphanFiles() {
	if s.files == nil {
		return
	}
	ids, err := s.store.OrphanLargeFiles()
	if err != nil {
		return
	}
	for _, id := range ids {
		_ = s.store.DeleteLargeFile(id)
		s.files.removeFile(id)
	}
	if len(ids) > 0 {
		log.Printf("concord/app: removed %d large files no message names", len(ids))
	}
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

// ---- the card's controls ----

// SafeFileName is the name a large file is saved under by default: the
// token's name is the sender's choice, so only its last path element,
// without control or direction characters or leading dots, at most 200
// bytes with a short extension kept. (lib/largefile.js saveName is the
// page's copy.)
func SafeFileName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r < 0x20, r >= 0x7f && r <= 0x9f, r == 0x200e, r == 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(name), "."))
	if name == "" {
		return "file"
	}
	if len(name) > 200 {
		ext := filepath.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		cut := 200 - len(ext)
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut] + ext
	}
	return name
}

// SaveLargeFileTo writes the plaintext of the large file token names (a
// token in a message held in channelID) to path, a place the person chose.
// What is not on this device yet is fetched first. The file appears whole
// or not at all: it is written beside path and renamed into place.
func (s *Service) SaveLargeFileTo(ctx context.Context, channelID, token, path string) error {
	if err := s.noFiles(); err != nil {
		return err
	}
	tok, err := parseUsableToken(token)
	if err != nil {
		return err
	}
	id := chunkstore.IDString(tok.FileID)
	if s.store.BlobBanned(id) || !s.holdsToken(channelID, id, token) {
		return fmt.Errorf("app: no message here carries that file")
	}
	if err := s.fetchLargeFile(ctx, channelID, tok); err != nil {
		return err
	}
	f, release, err := s.files.acquire(id)
	if err != nil {
		return err
	}
	defer release()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".concord-save-*")
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	pr := f.PlainReader(tok.Key.Derive(), tok.Size, nil)
	if _, err := io.CopyBuffer(tmp, io.NewSectionReader(pr, 0, tok.Size), make([]byte, 1<<20)); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	done = true
	s.store.TouchLargeFile(id)
	return nil
}

// PauseLargeFile stops the download of the file token names; what came
// stays, and DownloadLargeFile continues from it.
func (s *Service) PauseLargeFile(token string) error {
	if err := s.noFiles(); err != nil {
		return err
	}
	tok, err := filecrypt.ParseToken(token)
	if err != nil {
		return err
	}
	id := chunkstore.IDString(tok.FileID)
	s.files.mu.Lock()
	d := s.files.downloads[id]
	s.files.paused[id] = true
	s.files.mu.Unlock()
	if d != nil {
		d.cancel()
		<-d.done
	}
	return nil
}

// RemoveLargeFile takes a file this device received off it, partial or
// whole, stopping its download. A file this device sent is refused: it may
// be the only copy, and goes when its message does.
func (s *Service) RemoveLargeFile(token string) error {
	if err := s.noFiles(); err != nil {
		return err
	}
	tok, err := filecrypt.ParseToken(token)
	if err != nil {
		return err
	}
	id := chunkstore.IDString(tok.FileID)
	if r, ok, _ := s.store.LargeFile(id); ok && r.Role == store.LargeFileSent {
		return fmt.Errorf("app: this device sent that file; it goes when its message is deleted")
	}
	s.files.mu.Lock()
	d := s.files.downloads[id]
	delete(s.files.paused, id)
	delete(s.files.lastErr, id)
	delete(s.files.tapped, id)
	s.files.mu.Unlock()
	if d != nil {
		d.cancel()
		<-d.done
	}
	_ = s.store.DeleteLargeFile(id)
	s.files.removeFile(id)
	s.files.roomMu.Lock()
	delete(s.files.askedIn, id)
	s.files.roomMu.Unlock()
	return nil
}

// LargeTransfer is one file moving, for the transfers strip.
type LargeTransfer struct {
	FileID string   `json:"fileId"`
	Dir    string   `json:"dir"` // "down" or "up"
	Name   string   `json:"name"`
	Size   int64    `json:"size"`
	Have   int64    `json:"have"`   // down: chunks held
	Chunks int64    `json:"chunks"` // chunks in the file
	Token  string   `json:"token,omitempty"`
	Sent   int64    `json:"sent,omitempty"` // up: bytes served this session
	Pct    int      `json:"pct,omitempty"`  // up: of the file, to the account that has most of it
	To     []string `json:"to,omitempty"`   // up: that account
}

// uploadIdle is how long after its last chunk an upload is still listed.
const uploadIdle = 10 * time.Second

// LargeTransfers lists the downloads running and the files this device
// served in the last few seconds.
func (s *Service) LargeTransfers() []LargeTransfer {
	if s.files == nil {
		return nil
	}
	lf := s.files
	var out []LargeTransfer
	lf.mu.Lock()
	ds := make([]*download, 0, len(lf.downloads))
	for _, d := range lf.downloads {
		ds = append(ds, d)
	}
	now := lf.now()
	for id, u := range lf.uploads {
		if now.Sub(u.last) > uploadIdle {
			continue
		}
		best, acct := u.best()
		pct := 0
		if u.chunks > 0 {
			pct = int(100 * best / u.chunks)
		}
		out = append(out, LargeTransfer{FileID: id, Dir: "up", Name: u.name, Size: u.size, Chunks: u.chunks, Sent: u.sent, Pct: pct, To: []string{acct}})
	}
	lf.mu.Unlock()
	for _, d := range ds {
		t := LargeTransfer{FileID: d.id, Dir: "down", Name: d.tok.Name, Size: d.tok.Size,
			Chunks: filecrypt.NumChunks(d.tok.Size), Token: d.tok.String()}
		d.mu.Lock()
		if d.f != nil {
			t.Have = d.f.HaveCount()
		}
		d.mu.Unlock()
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir+out[i].FileID < out[j].Dir+out[j].FileID })
	return out
}

// best is the account that has fetched the most distinct chunks, and how
// many. For a caller holding lf.mu.
func (u *upload) best() (int64, string) {
	var n int64
	acct := ""
	for a, got := range u.byAcct {
		if c := int64(len(got)); c > n || c == n && a < acct {
			n, acct = c, a
		}
	}
	return n, acct
}

// noteServed records chunk i of file id served to account acct.
func (s *Service) noteServed(id, acct string, i int64, n int) {
	lf := s.files
	lf.mu.Lock()
	u := lf.uploads[id]
	lf.mu.Unlock()
	if u == nil {
		// The name is the token's, from a message that names the file.
		u = &upload{started: lf.now(), byAcct: map[string]map[int64]bool{}}
		if f, release, err := lf.acquire(id); err == nil {
			u.chunks, u.size = f.Manifest().Chunks(), f.Manifest().Size
			release()
		}
		if ids, err := s.store.MessagesNamingBlob(id, 4); err == nil {
			for _, mid := range ids {
				if m, ok, _ := s.store.MessageByID(mid); ok {
					// An album names several files: the one with this id.
					for _, t := range filecrypt.TokenRe.FindAllString(m.Content, maxAlbumParts) {
						if tok, err := filecrypt.ParseToken(t); err == nil && hex.EncodeToString(tok.FileID[:]) == id {
							u.name = tok.Name
							break
						}
					}
					if u.name != "" {
						break
					}
				}
			}
		}
		lf.mu.Lock()
		if prev := lf.uploads[id]; prev != nil {
			u = prev
		} else {
			lf.uploads[id] = u
		}
		lf.mu.Unlock()
	}
	lf.mu.Lock()
	defer lf.mu.Unlock()
	u.sent += int64(n)
	u.last = lf.now()
	got := u.byAcct[acct]
	if got == nil {
		got = map[int64]bool{}
		u.byAcct[acct] = got
	}
	got[i] = true
}

// deliveredTo lists the accounts that have fetched every chunk of file id
// from this device this session.
func (lf *largeFiles) deliveredTo(id string) []string {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	u := lf.uploads[id]
	if u == nil || u.chunks == 0 {
		return nil
	}
	var out []string
	for a, got := range u.byAcct {
		if int64(len(got)) == u.chunks {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

// ConnectionMetered reports whether the shell said this device's connection
// is billed (SetMetered): the card asks before a large download on it.
func (s *Service) ConnectionMetered() bool { return s.host != nil && s.host.Metered() }
