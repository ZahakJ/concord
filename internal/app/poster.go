package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/ZahakJ/concord/internal/imgmeta"
)

// A video's poster frame. The sender's renderer draws the first frame worth
// showing (frontend lib/poster.js) and hands it over with the video
// (SendVideo); it is cleaned like any picture, sealed as a blob of its own,
// and named by a rider right after the file token:
//
//	[file](concord://file/v1/...)[lp](concord://lp/v1/<base64url JSON>)
//
// with the JSON
//
//	[{"po":"<video blob id>","i":{"b":"<poster blob id>","k":"<keys>","t":"jpeg"},"w":1920,"h":1080,"d":12500}]
//
// w, h and d (milliseconds) are what the sender's renderer measured; the
// player only uses them to reserve the frame's shape and to show a length
// before anything is fetched. The file token is unchanged, so every build
// still shows the video. The [lp] rider is the one token every release since
// v0.61 removes from a body and draws nothing from, and whose "i"."b" those
// releases' stores already index as a blob the message names
// (store.BlobIDsIn): an older member keeps and serves the poster while
// showing what it always showed.
//
// The poster is never decoded here: only its header is read, to hold it to
// a size that is a poster and not a second picture.

// maxPosterPlain caps a poster's bytes; maxPosterSide its header's sides.
const (
	maxPosterPlain = 512 << 10
	maxPosterSide  = 1920
)

type videoPoster struct {
	dataURL string
	w, h    int
	durMS   int64
}

type posterBlob struct {
	Blob string `json:"b"`
	Keys string `json:"k"`
	Type string `json:"t"`
}

type posterRef struct {
	Of    string     `json:"po"`
	Image posterBlob `json:"i"`
	W     int        `json:"w,omitempty"`
	H     int        `json:"h,omitempty"`
	DurMS int64      `json:"d,omitempty"`
}

// posterRider seals p and returns the rider naming it for the video videoID,
// or "" when there is no poster or it is not one.
func (s *Service) posterRider(videoID string, p videoPoster) string {
	if p.dataURL == "" {
		return ""
	}
	m := dataURLRe.FindStringSubmatch(p.dataURL)
	if m == nil || (m[1] != "jpeg" && m[1] != "png" && m[1] != "webp") {
		return ""
	}
	plain, err := base64.StdEncoding.DecodeString(m[2])
	if err != nil || len(plain) == 0 || len(plain) > maxPosterPlain {
		return ""
	}
	if plain, err = cleanImage(plain); err != nil {
		return ""
	}
	if imgmeta.Format(plain) != m[1] {
		return ""
	}
	w, h, err := imgmeta.Size(plain)
	if err != nil || w <= 0 || h <= 0 || w > maxPosterSide || h > maxPosterSide {
		return ""
	}
	id, keys, err := s.sealBlob(plain)
	if err != nil {
		return ""
	}
	ref := posterRef{Of: videoID, Image: posterBlob{Blob: id, Keys: keys, Type: m[1]}}
	if p.w > 0 && p.w <= 99999 && p.h > 0 && p.h <= 99999 {
		ref.W, ref.H = p.w, p.h
	}
	if p.durMS > 0 && p.durMS <= 1e11 {
		ref.DurMS = p.durMS
	}
	j, _ := json.Marshal([]posterRef{ref})
	return fmt.Sprintf("[lp](concord://lp/v1/%s)", base64.RawURLEncoding.EncodeToString(j))
}
