package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/chunkstore"
	"github.com/ZahakJ/concord/internal/filecrypt"
	cnet "github.com/ZahakJ/concord/internal/net"
	"github.com/ZahakJ/concord/internal/store"
)

// Direct transfer of large files over /concord/file/1.0.0 (internal/net,
// file.go). The receiver pulls; any connected member of the guild or DM the
// file's message is in may serve it, the sender, the sender's other devices
// and every member who already holds chunks of it alike, since every source
// serves the same ciphertext.
//
// A request is a JSON object {"f": file id, "op": ...}:
//
//	"m"            one frame: the manifest
//	"h"            one frame: the bitmap of chunks the peer holds
//	"c", "i", "n"  n frames (1 to 16): chunks i to i+n-1, each the sealed
//	               chunk or an empty frame for one the peer does not hold;
//	               or, to a peer in scope when every serving slot is
//	               taken, the one frame {1} ("busy", ask again later)
//
// A file the peer does not hold, and a file the asking peer may not have,
// get the same answer: an empty frame for "m" and "h", n empty frames for
// "c". The serve scope is the blob's (blobFor): a file a held, undeleted
// message names, served only to members of a guild or DM that message is
// in.
//
// The receiver checks the manifest against the file id, and every chunk
// against the manifest before it is written (chunkstore). A source that
// sends a chunk that does not match is dropped for the rest of the
// transfer. A chunk once verified is never asked for again: requests name
// only missing chunks, and the bitmap survives restarts.

const (
	fileChunksPerRequest = 16
	fileStreamsPerSource = 4
	fileMaxSources       = 4
	// fileServePerPeer and fileServeTotal bound the chunk requests this
	// device serves at once, per asking peer and in all: one peer cannot take
	// every upload slot from the others.
	fileServePerPeer = fileStreamsPerSource
	fileServeTotal   = 16
	fileRescan       = 2 * time.Second
	// fileWorkerFailures is how many failed requests in a row stop a
	// worker, and how many answers that withheld a chunk the source said it
	// held back the source off.
	fileWorkerFailures = 3
	// fileMinRate is the slowest, in bytes a second, a source may send a
	// chunk while another source is serving the same download; one slower
	// is backed off. A lone source is not held to it: anything beats
	// nothing.
	fileMinRate = 32 << 10
)

// fileBusy is the one-frame "every serving slot is taken" answer. A sealed
// chunk is never one byte, so it cannot be mistaken for one.
var fileBusy = []byte{1}

// Variables so tests can shorten them.
var (
	// fileReqTimeout bounds waiting for a source to start answering (and
	// for a serving slot).
	fileReqTimeout = 30 * time.Second
	// fileSourceWait is how long a download waits with no usable source
	// before it gives up for now (it resumes from its bitmap when asked
	// again).
	fileSourceWait = 30 * time.Second
	// fileReissueAfter is how long a chunk is in flight from one source
	// before an idle source may ask for it too.
	fileReissueAfter = 5 * time.Second
	// fileBackoff is how long a source that withheld or trickled chunks is
	// left out of a download.
	fileBackoff = 30 * time.Second
)

// fileTestHooks let tests watch and disturb transfers. Nothing in the
// product sets them.
type fileTestHooks struct {
	// corruptServe flips a byte of every chunk served to p.
	corruptServe func(to peer.ID) bool
	// served is told of every chunk served.
	served func(to peer.ID, i int64)
	// requested is told the chunks of every chunk request made, with
	// whether each was already held when asked for.
	requested func(from peer.ID, idx []int64, held []bool)
	// written is told of every chunk written by a download.
	written func(i int64)
	// requestFailed is told of every chunk request that failed.
	requestFailed func(err error)
	// withhold makes this device answer p's chunk requests with empty
	// frames, as a source that claims chunks and never sends them would.
	withhold func(to peer.ID) bool
	// manifestless makes this device answer every manifest request empty.
	manifestless bool
}

type fileRequest struct {
	F  string `json:"f"`
	Op string `json:"op"`
	I  int64  `json:"i,omitempty"`
	N  int    `json:"n,omitempty"`
}

// ---- serving ----

// serveLimiter bounds concurrent chunk serving, per asking account (all
// its devices together) and in total.
type serveLimiter struct {
	mu     sync.Mutex
	total  int
	byPeer map[string]int
	wake   chan struct{}
}

func newServeLimiter() *serveLimiter {
	return &serveLimiter{byPeer: map[string]int{}, wake: make(chan struct{})}
}

// acquire waits for a slot for account p, or until ctx ends.
func (l *serveLimiter) acquire(ctx context.Context, p string) bool {
	for {
		l.mu.Lock()
		if l.byPeer[p] < fileServePerPeer && l.total < fileServeTotal {
			l.byPeer[p]++
			l.total++
			l.mu.Unlock()
			return true
		}
		wake := l.wake
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-wake:
		}
	}
}

func (l *serveLimiter) release(p string) {
	l.mu.Lock()
	if l.byPeer[p]--; l.byPeer[p] <= 0 {
		delete(l.byPeer, p)
	}
	l.total--
	close(l.wake)
	l.wake = make(chan struct{})
	l.mu.Unlock()
}

// fileFor opens file id for the asking peer, or returns nil: not held, or
// not this peer's to have. fp is the asking account.
func (s *Service) fileFor(p peer.ID, id string) (f *chunkstore.File, release func(), fp string) {
	fp = s.presence(p).Fingerprint
	if fp == "" || !hexBlobID(id) {
		return nil, nil, ""
	}
	scope, ok := s.store.BlobServeScope(id)
	if !ok || !s.inBlobScope(fp, scope) {
		return nil, nil, ""
	}
	f, release, err := s.files.acquire(id)
	if err != nil {
		return nil, nil, ""
	}
	return f, release, fp
}

func hexBlobID(id string) bool { return blobIDRe.MatchString(id) }

// handleFileRequest answers one /concord/file/1.0.0 request.
func (s *Service) handleFileRequest(ctx context.Context, from peer.ID, raw []byte, send func([]byte) error) {
	var req fileRequest
	if json.Unmarshal(raw, &req) != nil {
		return
	}
	switch req.Op {
	case "m", "h":
	case "c":
		if req.N < 1 || req.N > fileChunksPerRequest || req.I < 0 || req.I >= filecrypt.MaxChunks {
			return
		}
	default:
		return
	}
	f, release, fp := s.fileFor(from, req.F)
	if release != nil {
		defer release()
	}
	switch req.Op {
	case "m":
		if f == nil || s.files.hooks.manifestless {
			_ = send(nil)
			return
		}
		_ = send(f.Manifest().Marshal())
	case "h":
		if f == nil {
			_ = send(nil)
			return
		}
		_ = send(f.Bitmap())
	case "c":
		if f != nil {
			ctx, cancel := context.WithTimeout(ctx, fileReqTimeout)
			ok := s.files.limiter.acquire(ctx, fp)
			cancel()
			if !ok {
				// Only a peer in scope gets here, so "busy" tells nobody
				// else that this device holds the file.
				_ = send(fileBusy)
				return
			}
			defer s.files.limiter.release(fp)
			if h := s.files.hooks.withhold; h != nil && h(from) {
				f = nil
			}
		}
		var buf []byte
		for k := 0; k < req.N; k++ {
			i := req.I + int64(k)
			var frame []byte
			if f != nil && f.Have(i) {
				if c, err := f.ReadChunk(i, buf); err == nil {
					buf, frame = c, c
					if h := s.files.hooks.corruptServe; h != nil && h(from) {
						frame = append([]byte(nil), c...)
						frame[len(frame)/2] ^= 0x40
					}
					if h := s.files.hooks.served; h != nil {
						h(from, i)
					}
				}
			}
			if send(frame) != nil {
				return
			}
			if len(frame) > 0 {
				s.noteServed(req.F, fp, i, len(frame))
			}
		}
	}
}

// ---- downloading ----

// download is one file being pulled.
type download struct {
	s *Service
	// asked: the person tapped for this file (Download, Save), so it may be
	// larger than the store's ceiling (roomOnDisk). A pull nobody asked for
	// (a read that reaches a file not here) is held to the ceiling.
	asked     atomic.Bool
	id        string
	channelID string
	guildID   string
	tok       filecrypt.Token
	ctx       context.Context
	cancel    context.CancelFunc

	ready chan struct{} // closed once f is set (the manifest is in)
	done  chan struct{} // closed when the download ends
	err   error         // why it ended, after done

	mu      sync.Mutex
	f       *chunkstore.File
	release func()
	// inflight counts the requests out for each chunk (two when an idle
	// source was given a slow one's chunk); since and owner are when and
	// from whom it was first asked for.
	inflight map[int64]int
	since    map[int64]time.Time
	owner    map[int64]peer.ID
	backoff  map[peer.ID]time.Time // sources left out until then
	strikes  map[peer.ID]int       // claimed chunks withheld, in a row
	prio     []int64
	waiters  map[int64][]chan struct{}
	bad      map[peer.ID]bool
	working  map[peer.ID]int
	progress chan struct{}
	saved    time.Time
}

// ErrLargeFileUnavailable: no connected member holds the file (or the rest
// of it) now. The chunks already verified stay; asking again resumes.
var ErrLargeFileUnavailable = errors.New("app: file not available from any connected member")

// startDownload starts pulling the file tok names for channelID, or returns
// the download already running (marked asked, if this call is). A file
// already complete returns a finished download.
func (s *Service) startDownload(channelID string, tok filecrypt.Token, asked bool) (*download, error) {
	if err := s.noFiles(); err != nil {
		return nil, err
	}
	id := chunkstore.IDString(tok.FileID)
	if s.store.BlobBanned(id) {
		return nil, errNotFound
	}
	if tok.Size > MaxDirectFileSize {
		return nil, fmt.Errorf("app: this file is over the %s a device takes directly", fmtSize(MaxDirectFileSize))
	}
	s.mu.RLock()
	guildID, ok := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("app: unknown channel")
	}
	s.files.mu.Lock()
	// A file the person tapped for counts as asked until it is whole or
	// removed, whoever resumes it (a read, the card going on, a bot). That
	// is accepted: the reserve still holds (roomToResume).
	asked = asked || s.files.tapped[id]
	if d := s.files.downloads[id]; d != nil {
		// One ending (failed, paused, or being removed) is not joined by a
		// tap: the tap starts a fresh one, so it is not swallowed by a pull
		// that has already given up. The old one's end leaves the new one
		// alone (run).
		if !asked || d.ctx.Err() == nil {
			if asked {
				d.asked.Store(true)
			}
			s.files.mu.Unlock()
			return d, nil
		}
	}
	delete(s.files.paused, id)
	delete(s.files.lastErr, id)
	ctx, cancel := context.WithCancel(s.ctx)
	d := &download{s: s, id: id, channelID: channelID, guildID: guildID, tok: tok, ctx: ctx, cancel: cancel,
		ready: make(chan struct{}), done: make(chan struct{}), inflight: map[int64]int{}, since: map[int64]time.Time{},
		owner: map[int64]peer.ID{}, backoff: map[peer.ID]time.Time{}, strikes: map[peer.ID]int{},
		waiters: map[int64][]chan struct{}{}, bad: map[peer.ID]bool{}, working: map[peer.ID]int{},
		progress: make(chan struct{}, 1)}
	d.asked.Store(asked)
	s.files.downloads[id] = d
	s.files.mu.Unlock()
	go d.run()
	return d, nil
}

// fetchLargeFile pulls the whole file and waits for it: the person asked
// (SaveLargeFileTo).
func (s *Service) fetchLargeFile(ctx context.Context, channelID string, tok filecrypt.Token) error {
	d, err := s.startDownload(channelID, tok, true)
	if err != nil {
		return err
	}
	select {
	case <-d.done:
		return d.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// DownloadLargeFile starts (or resumes) pulling the large file token names,
// a token in a message held in channelID, because the person tapped for it.
// It returns at once.
func (s *Service) DownloadLargeFile(channelID, token string) error {
	return s.DownloadLargeFileAs(channelID, token, true)
}

// DownloadLargeFileAs is DownloadLargeFile, saying whether the person asked
// (a tap) or something acting for them did (a bot): only the first may pass
// the store's ceiling (roomOnDisk).
func (s *Service) DownloadLargeFileAs(channelID, token string, asked bool) error {
	return s.downloadLargeFile(channelID, token, asked)
}

func (s *Service) downloadLargeFile(channelID, token string, asked bool) error {
	if err := s.noFiles(); err != nil {
		return err
	}
	tok, err := parseUsableToken(token)
	if err != nil {
		return err
	}
	if !s.holdsToken(channelID, chunkstore.IDString(tok.FileID), token) {
		return fmt.Errorf("app: no message here carries that file")
	}
	if asked {
		s.files.mu.Lock()
		s.files.tapped[chunkstore.IDString(tok.FileID)] = true
		s.files.mu.Unlock()
	}
	_, err = s.startDownload(channelID, tok, asked)
	return err
}

// LargeFileState is where a large file stands on this device.
type LargeFileState struct {
	Held        bool  `json:"held"`
	Complete    bool  `json:"complete"`
	Downloading bool  `json:"downloading"`
	Have        int64 `json:"have"`
	Chunks      int64 `json:"chunks"`
	Size        int64 `json:"size"`
	// Paused: the person stopped the download. Error: why the last
	// download ended otherwise, if it did not complete.
	Paused bool   `json:"paused"`
	Error  string `json:"error,omitempty"`
	// DeliveredTo: the accounts that fetched all of it from this device
	// this session (a file this device sent).
	DeliveredTo []string `json:"deliveredTo,omitempty"`
}

// LargeFileStatus reports the file a token names.
func (s *Service) LargeFileStatus(token string) (LargeFileState, error) {
	if err := s.noFiles(); err != nil {
		return LargeFileState{}, err
	}
	tok, err := filecrypt.ParseToken(token)
	if err != nil {
		return LargeFileState{}, err
	}
	id := chunkstore.IDString(tok.FileID)
	st := LargeFileState{Size: tok.Size, Chunks: filecrypt.NumChunks(tok.Size)}
	s.files.mu.Lock()
	_, st.Downloading = s.files.downloads[id]
	st.Paused = s.files.paused[id]
	st.Error = s.files.lastErr[id]
	s.files.mu.Unlock()
	st.DeliveredTo = s.files.deliveredTo(id)
	if f, release, err := s.files.acquire(id); err == nil {
		st.Held, st.Have, st.Complete = true, f.HaveCount(), f.Complete()
		release()
	}
	return st, nil
}

// needChunk waits until chunk i of the file is held, pulling it first.
func (s *Service) needChunk(ctx context.Context, channelID string, tok filecrypt.Token, i int64) error {
	d, err := s.startDownload(channelID, tok, false)
	if err != nil {
		return err
	}
	return d.need(ctx, i)
}

func (d *download) waitReady(ctx context.Context) error {
	select {
	case <-d.ready:
		return nil
	case <-d.done:
		if d.err != nil {
			return d.err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// need moves chunk i to the front and waits for it.
func (d *download) need(ctx context.Context, i int64) error {
	if err := d.waitReady(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	f := d.f
	if f.Have(i) {
		d.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	d.waiters[i] = append(d.waiters[i], ch)
	d.prio = append([]int64{i}, d.prio...)
	d.mu.Unlock()
	d.kick()
	select {
	case <-ch:
		return nil
	case <-d.done:
		if f.Have(i) {
			return nil
		}
		if d.err != nil {
			return d.err
		}
		return ErrLargeFileUnavailable
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *download) kick() {
	select {
	case d.progress <- struct{}{}:
	default:
	}
}

// sources are the connected peers that are members of the file's guild.
func (d *download) sources() []peer.ID {
	var out []peer.ID
	for _, p := range d.s.host.Peers() {
		if d.s.guildHasMember(d.guildID, d.s.presence(p).Fingerprint) {
			out = append(out, p)
		}
	}
	return out
}

func (d *download) request(p peer.ID, req fileRequest, each func([]byte) error) error {
	raw, _ := json.Marshal(req)
	ctx := d.ctx
	var lim cnet.FileLimits
	if req.Op != "c" {
		// A manifest or a bitmap is one small answer. A run of chunks is
		// not bounded by a clock: on a slow link it may take minutes. The
		// stream gives up when it stops moving, and when another source
		// is serving too, when a chunk comes slower than fileMinRate.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(d.ctx, fileReqTimeout)
		defer cancel()
	} else {
		lim.MaxFrame = filecrypt.SealedChunkSize
		if d.othersServing(p) {
			lim.MinRate = fileMinRate
		}
	}
	return d.s.host.RequestFile(ctx, p, raw, lim, each)
}

// othersServing reports whether a source other than p is serving.
func (d *download) othersServing(p peer.ID) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for q := range d.working {
		if q != p {
			return true
		}
	}
	return false
}

// usable reports whether p may serve this download now: not caught sending
// a wrong chunk, not backed off. For a caller holding d.mu.
func (d *download) usable(p peer.ID) bool {
	return !d.bad[p] && !time.Now().Before(d.backoff[p])
}

// backOff leaves p out for fileBackoff.
func (d *download) backOff(p peer.ID) {
	d.mu.Lock()
	d.backoff[p] = time.Now().Add(fileBackoff)
	d.strikes[p] = 0
	d.mu.Unlock()
}

// openOrFetchManifest opens the file if a previous run left it, or asks the
// sources for the manifest and creates it.
func (d *download) openOrFetchManifest() error {
	s := d.s
	if f, release, err := s.files.acquire(d.id); err == nil {
		if f.Manifest().Size != d.tok.Size {
			release()
			return fmt.Errorf("app: the file here does not match its token")
		}
		// A resume writes the rest of a partial file: the device must still
		// keep its margin free beside it (pending counts the rest already).
		if !f.Complete() {
			if err := s.roomToResume(d.tok.Size); err != nil {
				release()
				return err
			}
		}
		d.f, d.release = f, release
		return nil
	}
	var m filecrypt.Manifest
	got := false
	deadline := time.Now().Add(fileSourceWait)
	for !got {
		for _, p := range d.sources() {
			err := d.request(p, fileRequest{F: d.id, Op: "m"}, func(frame []byte) error {
				if len(frame) == 0 || sha256.Sum256(frame) != d.tok.FileID {
					return nil
				}
				pm, err := filecrypt.ParseManifest(frame)
				if err != nil || pm.Size != d.tok.Size {
					return nil
				}
				m, got = pm, true
				return nil
			})
			_ = err
			if got {
				break
			}
		}
		if got {
			break
		}
		if time.Now().After(deadline) {
			return ErrLargeFileUnavailable
		}
		select {
		case <-d.ctx.Done():
			return d.ctx.Err()
		case <-time.After(fileRescan):
		}
	}
	// Room is made now, when the bytes are about to come, against the free
	// space as it is now.
	unreserve, err := s.reserve(roomReq{size: m.Size, asked: d.asked.Load(), id: d.id})
	if err != nil {
		return err
	}
	// The reservation holds the room until the row counts it.
	defer unreserve()
	f, err := s.files.cs.Create(m)
	if err != nil {
		return err
	}
	_ = f.Close()
	if err := s.store.AddLargeFile(store.LargeFileRow{ID: d.id, Size: m.Size, Chunks: m.Chunks(), Role: store.LargeFileReceived}); err != nil {
		s.files.removeFile(d.id)
		return err
	}
	f, release, err := s.files.acquire(d.id)
	if err != nil {
		return err
	}
	d.f, d.release = f, release
	return nil
}

func (d *download) run() {
	defer func() {
		d.cancel()
		d.mu.Lock()
		if d.f != nil {
			_ = d.f.Sync()
			_ = d.s.store.SetLargeFileHave(d.id, d.f.HaveCount())
		}
		d.mu.Unlock()
		if d.release != nil {
			d.release()
		}
		complete := d.f != nil && d.f.Complete()
		d.s.files.mu.Lock()
		// Replaced by a tap's fresh download (startDownload): that one owns
		// the file's state now.
		if d.s.files.downloads[d.id] == d {
			delete(d.s.files.downloads, d.id)
			if d.err != nil && !errors.Is(d.err, context.Canceled) && d.s.ctx.Err() == nil {
				d.s.files.lastErr[d.id] = d.err.Error()
			}
			if complete {
				delete(d.s.files.tapped, d.id)
			}
		}
		d.s.files.mu.Unlock()
		close(d.done)
	}()
	if err := d.openOrFetchManifest(); err != nil {
		d.err = err
		return
	}
	close(d.ready)
	var wg sync.WaitGroup
	defer wg.Wait()
	idleSince := time.Now()
	for !d.f.Complete() {
		// Every new source's holdings first, then the workers of all of
		// them, so the first source's workers do not take every chunk
		// before the second is counted (next sizes runs by the workers).
		type newSource struct {
			p    peer.ID
			have *sourceHave
		}
		var fresh []newSource
		for _, p := range d.sources() {
			d.mu.Lock()
			skip := !d.usable(p) || d.working[p] > 0 || len(d.working)+len(fresh) >= fileMaxSources
			d.mu.Unlock()
			if skip {
				continue
			}
			if have := d.askHave(p); have != nil {
				fresh = append(fresh, newSource{p, have})
			}
		}
		d.mu.Lock()
		for _, ns := range fresh {
			d.working[ns.p] = fileStreamsPerSource
		}
		d.mu.Unlock()
		for _, ns := range fresh {
			for w := 0; w < fileStreamsPerSource; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					d.worker(ns.p, ns.have)
				}()
			}
		}
		started := len(fresh) > 0
		d.mu.Lock()
		busy := len(d.working) > 0
		d.mu.Unlock()
		if busy || started {
			idleSince = time.Now()
		} else if time.Since(idleSince) > fileSourceWait {
			d.err = ErrLargeFileUnavailable
			return
		}
		select {
		case <-d.ctx.Done():
			d.err = d.ctx.Err()
			return
		case <-d.progress:
		case <-time.After(fileRescan):
		}
	}
	d.cancel()
}

// askHave returns the chunks p holds, or nil.
func (d *download) askHave(p peer.ID) *sourceHave {
	var bits []byte
	_ = d.request(p, fileRequest{F: d.id, Op: "h"}, func(frame []byte) error {
		if int64(len(frame)) == (d.f.Manifest().Chunks()+7)/8 {
			bits = append([]byte(nil), frame...)
		}
		return nil
	})
	if bits == nil {
		return nil
	}
	return &sourceHave{bits: bits}
}

// sourceHave is what one source holds, as it last said.
type sourceHave struct {
	mu   sync.Mutex
	bits []byte
}

func (h *sourceHave) has(i int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.bits[i/8]&(1<<(i%8)) != 0
}

func (h *sourceHave) drop(i int64) {
	h.mu.Lock()
	h.bits[i/8] &^= 1 << (i % 8)
	h.mu.Unlock()
}

// next picks the next run of chunks to ask p for: the first wanted chunk
// (an asked-for one first) that p holds, nobody is fetching and is not held,
// and the ones after it while that stays true. When there is none, it gives
// p chunks another source has had in flight for fileReissueAfter (p is
// idle, that source may be stalling); wait says there are chunks p could
// take that way later.
func (d *download) next(p peer.ID, have *sourceHave) (run []int64, wait bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := d.f.Manifest().Chunks()
	free := func(i int64) bool { return i < n && d.inflight[i] == 0 && !d.f.Have(i) && have.has(i) }
	now := time.Now()
	stale := func(i int64) bool {
		return i < n && d.inflight[i] == 1 && d.owner[i] != p && !d.f.Have(i) && have.has(i) &&
			now.Sub(d.since[i]) >= fileReissueAfter
	}
	keep := d.prio[:0]
	for _, i := range d.prio {
		if !d.f.Have(i) {
			keep = append(keep, i)
		}
	}
	d.prio = keep
	first := func(ok func(int64) bool) int64 {
		for _, i := range d.prio {
			if ok(i) {
				return i
			}
		}
		for i := int64(0); i < n; i++ {
			if ok(i) {
				return i
			}
		}
		return -1
	}
	ok := free
	start := first(free)
	runLen := 0
	if start >= 0 {
		// Runs are sized so every worker of every source has work: all of
		// a small file in one source's first requests would leave the
		// others idle.
		workers := 0
		for _, w := range d.working {
			workers += w
		}
		nfree := int64(0)
		for i := int64(0); i < n; i++ {
			if d.inflight[i] == 0 && !d.f.Have(i) {
				nfree++
			}
		}
		runLen = int(min(int64(fileChunksPerRequest), max(1, nfree/int64(max(1, workers)))))
	} else {
		ok, start = stale, first(stale)
		if start < 0 {
			for i, c := range d.inflight {
				if c == 1 && d.owner[i] != p && have.has(i) && !d.f.Have(i) {
					return nil, true
				}
			}
			return nil, false
		}
		runLen = fileStreamsPerSource
	}
	for i := start; i < n && len(run) < runLen && ok(i); i++ {
		if d.inflight[i] == 0 {
			d.since[i], d.owner[i] = now, p
		}
		d.inflight[i]++
		run = append(run, i)
	}
	return run, false
}

var (
	errBadSource  = errors.New("app: a source sent a chunk that is not the file's")
	errSourceBusy = errors.New("app: the source has no free serving slot")
)

func (d *download) worker(p peer.ID, have *sourceHave) {
	defer func() {
		d.mu.Lock()
		if d.working[p]--; d.working[p] <= 0 {
			delete(d.working, p)
		}
		d.mu.Unlock()
		d.kick()
	}()
	failures := 0
	for d.ctx.Err() == nil {
		d.mu.Lock()
		usable := d.usable(p)
		d.mu.Unlock()
		if !usable {
			return
		}
		run, wait := d.next(p, have)
		if run == nil {
			if !wait {
				return
			}
			select {
			case <-d.ctx.Done():
				return
			case <-time.After(fileReissueAfter / 4):
			}
			continue
		}
		if h := d.s.files.hooks.requested; h != nil {
			held := make([]bool, len(run))
			for k, i := range run {
				held[k] = d.f.Have(i)
			}
			h(p, run, held)
		}
		k, withheld, got := 0, 0, 0
		err := d.request(p, fileRequest{F: d.id, Op: "c", I: run[0], N: len(run)}, func(frame []byte) error {
			if k == 0 && len(frame) == 1 && frame[0] == fileBusy[0] {
				return errSourceBusy
			}
			if k >= len(run) {
				return errBadSource
			}
			i := run[k]
			k++
			if len(frame) == 0 {
				// The bitmap said p holds it: a withheld chunk.
				withheld++
				have.drop(i)
				d.done1(i, false)
				return nil
			}
			wasHeld := d.f.Have(i)
			if err := d.f.WriteChunk(i, frame); err != nil {
				d.done1(i, false)
				if errors.Is(err, chunkstore.ErrBadChunk) {
					return errBadSource
				}
				return err
			}
			got++
			if !wasHeld {
				if h := d.s.files.hooks.written; h != nil {
					h(i)
				}
			}
			d.done1(i, true)
			return nil
		})
		for _, i := range run[min(k, len(run)):] {
			d.done1(i, false)
		}
		if err != nil {
			if h := d.s.files.hooks.requestFailed; h != nil {
				h(err)
			}
		}
		// A source that keeps withholding the chunks it claims is backed
		// off, or it would be asked again at every rescan.
		d.mu.Lock()
		if got > 0 {
			d.strikes[p] = 0
		}
		if withheld > 0 {
			d.strikes[p]++
		}
		struck := d.strikes[p] >= fileWorkerFailures
		d.mu.Unlock()
		if struck {
			d.backOff(p)
			return
		}
		switch {
		case errors.Is(err, errBadSource):
			d.mu.Lock()
			d.bad[p] = true
			d.mu.Unlock()
			return
		case errors.Is(err, cnet.ErrFileTooSlow):
			d.backOff(p)
			return
		case errors.Is(err, errSourceBusy):
			return // asked again at a rescan
		case err != nil || withheld > 0:
			if failures++; failures >= fileWorkerFailures {
				return
			}
			select {
			case <-d.ctx.Done():
				return
			case <-time.After(time.Duration(failures) * 300 * time.Millisecond):
			}
		default:
			failures = 0
		}
	}
}

// done1 ends chunk i's flight; got says it is now held.
func (d *download) done1(i int64, got bool) {
	d.mu.Lock()
	if d.inflight[i]--; d.inflight[i] <= 0 {
		delete(d.inflight, i)
		delete(d.since, i)
		delete(d.owner, i)
	}
	ws := d.waiters[i]
	if got {
		delete(d.waiters, i)
	}
	save := got && time.Since(d.saved) > time.Second
	if save {
		d.saved = time.Now()
	}
	d.mu.Unlock()
	if got {
		for _, w := range ws {
			close(w)
		}
	}
	if save {
		_ = d.s.store.SetLargeFileHave(d.id, d.f.HaveCount())
	}
	d.kick()
}
