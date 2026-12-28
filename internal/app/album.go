package app

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/filecrypt"
	"github.com/ZahakJ/concord/internal/store"
)

// Albums: several attachments and their caption sent as ONE message.
//
// A message body has always been able to carry more than one attachment
// token: every build since attachments existed finds all of them
// (lib/attachments.js parses with matchAll) and draws two or more pictures as
// a grid, and each file as its own card. What was missing was a way to send
// such a message. The composer sent each attachment as a message of its own,
// with the caption on the last, and each landed when its own upload finished.
//
// An album is sent in two steps, because its parts do not fit one request: a
// small file travels to the core as a data URL of up to ~34 MiB, and the RPC
// body is capped at 48 MiB. So each small attachment is PREPARED first
// (PrepareAttachment: cleaned, sealed and stored exactly as SendAttachment or
// SendFile would, but not sent), a large one is STAGED as it always has been
// (the ingest endpoint), and SendAlbum then sends one message naming them all.
// Nothing is sent until every part is ready, and a part the core refuses
// (a file it would have to send as it is, say) is refused at its own step,
// before anything has gone out.
//
// The body is the tokens in the order given, one per line, then the caption:
//
//	![image](concord://attach/v1/…)
//	[file](concord://file/v1/…)
//	[file](concord://file/v2/…)
//	Large file. Update Concord to open it.
//	the caption
//
// which is exactly what an older build already reads: it strips the tokens,
// shows the caption, and draws every attachment below it.

// maxAlbumParts bounds one album, by what one message body can keep. The
// store indexes at most store.BlobRefsPerBody (64) blob ids per body, and
// only an indexed blob is kept, served and released with its message. A part
// names at most two blobs (a picture and its scaled preview, or a video and
// its poster); four are left for pictures of link previews in the caption.
// So (64 - 4) / 2 = 30.
//
// Memory does not set it. Parts are prepared one request at a time, so the
// core's peak while preparing is one file's (a 25 MiB file: its data URL,
// the decoded bytes, the cleaned copy and the ciphertext, about 110 MB, freed
// before the next), whatever the album's size; a prepared part is a token of a
// few hundred bytes. What a page holds is its tray, before the album exists.
const maxAlbumParts = (store.BlobRefsPerBody - albumCaptionRefs) / 2

// albumCaptionRefs is the blob ids an album's caption may name (link
// preview pictures) within store.BlobRefsPerBody.
const albumCaptionRefs = 4

// maxPrepared bounds the attachments prepared and not yet sent. The blobs are
// already in the attachment cache; what is held here is their tokens, a few
// hundred bytes each. The oldest is let go first.
const maxPrepared = 64

// preparedTTL is how long a prepared attachment waits for its album. A page
// that prepared one and went away leaves only a cached blob behind.
const preparedTTL = 6 * time.Hour

var errPreparedGone = errors.New("app: an attachment of this message is no longer prepared; add it again")

// AlbumPartMarker is in the error SendAlbum returns for a part it could not
// send, followed by the part's number from 1: "(album part 2)". A page that
// sent the album uses it to put the refusal on that part.
const AlbumPartMarker = "(album part "

type preparedPart struct {
	token string
	at    time.Time
}

type albumState struct {
	mu       sync.Mutex
	prepared map[string]preparedPart
}

// AttachmentItem is one attachment to prepare. Kind "image" is a picture
// drawn inline (as SendAttachment and SendOriginalAttachment send it); kind
// "file" is any file (as SendFile, SendFileAsIs, SendFileWithoutText and
// SendVideo send it).
type AttachmentItem struct {
	Kind    string `json:"kind"`
	DataURL string `json:"dataUrl"`
	// Images: the size the page measured, the composer's per-picture
	// controls, and "send the original" (no scaling).
	W        int    `json:"w,omitempty"`
	H        int    `json:"h,omitempty"`
	Spoiler  bool   `json:"spoiler,omitempty"`
	Name     string `json:"name,omitempty"`
	Desc     string `json:"desc,omitempty"`
	Original bool   `json:"original,omitempty"`
	// Files: the name shown on the card, and the send mode: "clean" (the
	// default), "asis" or "droptext", as for SendStagedFile.
	Filename string `json:"filename,omitempty"`
	Mode     string `json:"mode,omitempty"`
	// Videos: a poster frame as a JPEG data URL, with the video's size and
	// length, as for SendVideo. W and H above are the video's.
	Poster string `json:"poster,omitempty"`
	DurMS  int64  `json:"durMs,omitempty"`
}

// AlbumPart names one attachment of an album: either one PrepareAttachment
// prepared, or a large file the ingest endpoint staged, with its send mode.
type AlbumPart struct {
	Prepared string `json:"prepared,omitempty"`
	Staged   string `json:"staged,omitempty"`
	Mode     string `json:"mode,omitempty"`
}

// PrepareAttachment cleans and seals one attachment for an album and returns
// the id SendAlbum names it by. It refuses what SendAttachment or SendFile
// would refuse, with the same errors (MediaAsIsMarker, MediaTextMarker), so a
// file to be held is held before anything is sent.
func (s *Service) PrepareAttachment(item AttachmentItem) (string, error) {
	var token string
	var err error
	switch item.Kind {
	case "image":
		_, token, err = s.sealAttachment(item.DataURL, item.W, item.H, item.Spoiler, item.Name, item.Desc, item.Original)
	case "file":
		md, merr := parseSendMode(item.Mode)
		if merr != nil {
			return "", merr
		}
		var poster *videoPoster
		if item.Poster != "" {
			poster = &videoPoster{dataURL: item.Poster, w: item.W, h: item.H, durMS: item.DurMS}
		}
		token, err = s.sealFile(item.DataURL, item.Filename, md, poster)
	default:
		return "", fmt.Errorf("app: an attachment is an \"image\" or a \"file\", not %q", item.Kind)
	}
	if err != nil {
		return "", err
	}
	id := randomHandle()
	now := time.Now()
	a := &s.album
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prepared == nil {
		a.prepared = map[string]preparedPart{}
	}
	for k, p := range a.prepared {
		if now.Sub(p.at) > preparedTTL {
			delete(a.prepared, k)
		}
	}
	for len(a.prepared) >= maxPrepared {
		oldest := ""
		for k, p := range a.prepared {
			if oldest == "" || p.at.Before(a.prepared[oldest].at) {
				oldest = k
			}
		}
		delete(a.prepared, oldest)
	}
	a.prepared[id] = preparedPart{token: token, at: now}
	return id, nil
}

// DiscardPreparedAttachment lets go of a prepared attachment that will not be
// sent. Its blob stays in the attachment cache, which evicts it in time.
func (s *Service) DiscardPreparedAttachment(id string) {
	s.album.mu.Lock()
	delete(s.album.prepared, id)
	s.album.mu.Unlock()
}

func (s *Service) preparedToken(id string) (string, bool) {
	s.album.mu.Lock()
	defer s.album.mu.Unlock()
	p, ok := s.album.prepared[id]
	if !ok || time.Since(p.at) > preparedTTL {
		return "", false
	}
	return p.token, true
}

// SendAlbum sends the parts, in the order given, and the text as one message:
// a picture album or a set of files with one caption under them. text,
// replyTo, dir and sendID are as for SendAttachment; with a sendID, a retry
// of an album that went out is that message and is not sent again.
//
// A part that cannot be sent (not prepared, no longer staged, a large file
// that would go as it is) fails the whole album before anything is sent, and
// the error ends with AlbumPartMarker and the part's number.
func (s *Service) SendAlbum(channelID string, parts []AlbumPart, text, replyTo, dir, sendID string) (domain.Message, error) {
	if len(parts) == 0 {
		return domain.Message{}, errors.New("app: an album needs at least one attachment")
	}
	if len(parts) > maxAlbumParts {
		return domain.Message{}, fmt.Errorf("app: an album holds at most %d attachments", maxAlbumParts)
	}
	return s.sendFilesOnce(channelID, sendID, func(id string) (domain.Message, error) {
		partErr := func(i int, err error) error {
			return fmt.Errorf("%w %s%d)", err, AlbumPartMarker, i+1)
		}
		lines := make([]string, 0, len(parts))
		var staged []*stagedFile
		seen := map[string]bool{}
		defer func() {
			for _, st := range staged {
				st.mu.Unlock()
			}
		}()
		for i, p := range parts {
			switch {
			case p.Prepared != "" && p.Staged == "":
				if seen["p"+p.Prepared] {
					return domain.Message{}, partErr(i, errors.New("app: the same attachment twice"))
				}
				seen["p"+p.Prepared] = true
				tok, ok := s.preparedToken(p.Prepared)
				if !ok {
					return domain.Message{}, partErr(i, errPreparedGone)
				}
				lines = append(lines, tok)
			case p.Staged != "" && p.Prepared == "":
				if seen["s"+p.Staged] {
					return domain.Message{}, partErr(i, errors.New("app: the same file twice"))
				}
				seen["s"+p.Staged] = true
				md, err := parseSendMode(p.Mode)
				if err != nil {
					return domain.Message{}, partErr(i, err)
				}
				if err := s.noFiles(); err != nil {
					return domain.Message{}, partErr(i, err)
				}
				s.files.mu.Lock()
				st := s.files.staged[p.Staged]
				s.files.mu.Unlock()
				if st == nil {
					return domain.Message{}, partErr(i, errStaged)
				}
				st.mu.Lock()
				staged = append(staged, st)
				if st.sent {
					return domain.Message{}, partErr(i, errStaged)
				}
				if err := s.finishStaged(st, md); err != nil {
					return domain.Message{}, partErr(i, err)
				}
				tok := filecrypt.Token{Size: st.size, Key: st.key, PlainHash: st.plainHash, Mime: st.mime, Name: st.name}
				if _, err := hex.Decode(tok.FileID[:], []byte(st.fileID)); err != nil {
					return domain.Message{}, partErr(i, err)
				}
				// The line a build that does not know large files shows goes
				// with its token, as in SendStagedFile.
				lines = append(lines, tok.String()+"\n"+LargeFileFallbackLine)
			default:
				return domain.Message{}, partErr(i, errors.New("app: an album part names one prepared attachment or one staged file"))
			}
		}
		msg, err := s.sendCore(channelID, withText(strings.Join(lines, "\n"), text), "", replyTo, "", dir, nil, true, id)
		if err != nil {
			return msg, err
		}
		for _, st := range staged {
			st.sent = true
			if err := s.store.MarkLargeFileSent(st.fileID); err != nil {
				log.Printf("concord/app: large file sent, its state not saved: %v", err)
			}
		}
		if len(staged) > 0 {
			s.files.mu.Lock()
			for _, p := range parts {
				if p.Staged != "" {
					delete(s.files.staged, p.Staged)
				}
			}
			s.files.mu.Unlock()
		}
		s.album.mu.Lock()
		for _, p := range parts {
			if p.Prepared != "" {
				delete(s.album.prepared, p.Prepared)
			}
		}
		s.album.mu.Unlock()
		return msg, nil
	})
}
