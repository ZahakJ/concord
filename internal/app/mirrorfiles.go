package app

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/bmffmeta"
	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/imgmeta"
)

// Mirrored files (docs/DISCORD-BRIDGE.md 6.2, 6.3): a file the bridge
// downloaded from Discord, sealed into an ordinary attachment and pinned on
// the bridge machine in a pool of its own.

// MaxMirroredFile is the largest file the bridge seals: the live path's
// limit. Larger files go by the large-file path, which mirroring does not
// use yet; the per-file cap is held under this.
const MaxMirroredFile = maxFilePlain

// ErrMirrorFileRefused: the file could not be opened safely, or is empty or
// over the limit. The runner writes a line in its place.
var ErrMirrorFileRefused = errors.New("app: the mirrored file was refused")

// SealMirroredFile seals the file name in dir, a download of the bridge's,
// and returns the token that stands for it in a message. dir is the
// bridge's own temporary directory; the file is opened with the importer's
// no-links, no-escape walk (OpenLocalAsset), so a link planted there leads
// nowhere. display is the name members see, sanitised here.
//
// The type comes from the bytes, never the name. A picture's dimensions are
// read from its header before anything else touches it; one too large to
// show, or over the inline size, goes as a file. Pictures and videos are
// cleaned as a member's are (prepareFile's routes); one the cleaners refuse
// is mirrored as a file, as it is, since Discord already shows it so.
//
// The blob is stored pinned for the guild, recorded in the mirror pool, and
// the pool is held under poolMax by unpinning its oldest blobs; unpinned is
// how many were.
func (s *Service) SealMirroredFile(guildID, dir, name, display string, poolMax int64) (token string, unpinned int, err error) {
	f, ok := chronimport.OpenLocalAsset(dir, name)
	if !ok {
		return "", 0, fmt.Errorf("%w: cannot be opened beneath the bridge's directory", ErrMirrorFileRefused)
	}
	raw, err := readCapped(f, MaxMirroredFile)
	f.Close()
	if err != nil || len(raw) == 0 {
		return "", 0, fmt.Errorf("%w: empty or over %d bytes", ErrMirrorFileRefused, MaxMirroredFile)
	}
	display = clampBytes(strings.ReplaceAll(chronimport.SanitizeName(display), "`", "'"), maxFilenameLen)
	if display == "" {
		display = "file"
	}

	inline := ""
	w, h := 0, 0
	switch routeOf(raw) {
	case routePicture:
		pw, ph, serr := imgmeta.Size(raw)
		if clean, cerr := cleanImage(raw); cerr == nil {
			raw = clean
			if serr == nil && pw > 0 && ph > 0 && int64(pw)*int64(ph) <= maxShowPixels && len(raw) <= maxAttachmentPlain {
				inline, w, h = imgmeta.Format(raw), pw, ph
			}
		}
	case routeMedia:
		if out, _, err := bmffmeta.StripBytesWith(raw, bmffmeta.Options{}); err == nil {
			raw = out
		}
	}

	blobID, keys, err := s.sealImportedBlob(guildID, raw)
	if err != nil {
		return "", 0, err
	}
	if unpinned, err = s.store.AddMirrorPoolBlob(guildID, blobID, int64(len(raw)), time.Now().Unix(), poolMax); err != nil {
		return "", 0, err
	}
	if inline != "" {
		return fmt.Sprintf("![image](concord://attach/v1/%s/%s/%s/%dx%d)", blobID, keys, inline, w, h), unpinned, nil
	}
	mime := sniffMime(raw)
	return fmt.Sprintf("[file](concord://file/v1/%s/%s/%d/%s/%s)", blobID, keys, len(raw),
		b64url.EncodeToString([]byte(mime)), b64url.EncodeToString([]byte(display))), unpinned, nil
}

// sniffMime is a file's type from its first bytes.
func sniffMime(b []byte) string {
	if bmffmeta.Sniff(b) {
		switch {
		case len(b) >= 12 && bytes.Contains(b[4:12], []byte("qt")):
			return "video/quicktime"
		default:
			return "video/mp4"
		}
	}
	m := http.DetectContentType(b)
	if i := strings.Index(m, ";"); i >= 0 {
		m = m[:i]
	}
	if !mimeRe.MatchString(m) {
		return "application/octet-stream"
	}
	return m
}

// MessageContent is the body of a message this device holds: the runner
// asks before fetching a message's files, so a replayed send fetches nothing
// and keeps the file lines it was sent with.
func (s *Service) MessageContent(id string) (string, bool) {
	m, ok, err := s.store.MessageByID(id)
	if err != nil || !ok {
		return "", false
	}
	return m.Content, true
}
