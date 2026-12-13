package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	goimage "image"
	"image/jpeg"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/secretbox"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/imgmeta"
	"github.com/ZahakJ/concord/internal/imgscale"
)

// Use this name and picture (docs/MIGRATION-DISCORD.md 2.9).
//
// Opt-in by the linked member, once, and never automatic: linking changes
// nothing in a profile. Apply is an ordinary profile change (or, for the
// name only in this guild, an ordinary nickname), and one Undo is kept on
// this device until the next profile edit.
//
// The picture comes, best first, from the full-size original the owner
// attached to the link, read from the export he located under the same
// rules the import used (AssetRoot, the no-links walk, a 2 MiB cap, the type
// from magic bytes, dimensions from the header before any decode); else from
// the archive's small portrait. The member's client treats an attached
// picture as untrusted, as it would any picture a peer handed it.

const (
	// linkPictureSide is the side the owner's client redraws the original at.
	linkPictureSide = 256
	// linkPictureBudget keeps the picture's data URI within the profile's
	// limit: base64 grows by a third, plus the URI's prefix.
	linkPictureBudget = (maxAvatarBytes - 64) / 4 * 3
	// linkPictureMaxSide bounds what the member's client will take.
	linkPictureMaxSide = 1024
	// The local Undo record.
	linkLookUndoKey = "chronlink_look_undo"
)

// linkPictureRe is the only token shape an entry's picture may have: an
// image attachment, JPEG or PNG, of a sensible size.
var linkPictureRe = regexp.MustCompile(`^concord://attach/v1/([0-9a-f]{64})/([A-Za-z0-9_-]{75})/(jpeg|png)/([0-9]{1,4})x([0-9]{1,4})$`)

// ownerLinkPicture reads the persona's original portrait from the located
// export and seals it, redrawn, as an attachment of the guild. "" when there
// is no map, no directory, no portrait, or anything about the file is wrong:
// the link is made without a picture and the member is offered the
// archive's portrait instead.
func (s *Service) ownerLinkPicture(guildID string, amap *authorMap, author int) string {
	if amap == nil || amap.Dir == "" {
		return ""
	}
	if _, chronID, ok := s.guildChronicle(guildID); !ok || amap.Chronicle != chronID {
		return ""
	}
	ma, ok := amap.author(author)
	if !ok || ma.Avatar == "" {
		return ""
	}
	asset, err := chronimport.ReadImageAsset(chronimport.AssetRoot(amap.Dir), ma.Avatar, chronimport.MaxArtBytes, chronimport.MaxArtSide)
	if err != nil {
		return ""
	}
	pic, err := redrawLinkPicture(asset.Raw)
	if err != nil {
		return ""
	}
	blobID, keys, err := s.sealImportedBlob(guildID, pic)
	if err != nil {
		return ""
	}
	side := linkPictureSide
	if cfg, _, err := goimage.DecodeConfig(bytes.NewReader(pic)); err == nil {
		side = cfg.Width
	}
	return fmt.Sprintf("concord://attach/v1/%s/%s/jpeg/%dx%d", blobID, keys, side, side)
}

// redrawLinkPicture strips the file, decodes its first frame under the
// decode caps, crops it square and draws it at 256 pixels (smaller only if
// that will not fit) as a JPEG within the profile's limit. Drawing from the
// pixels alone also leaves behind anything the file carried besides them.
func redrawLinkPicture(raw []byte) ([]byte, error) {
	clean, err := imgmeta.Strip(raw)
	if err != nil {
		return nil, err
	}
	img, err := imgscale.Decode(context.Background(), clean)
	if err != nil {
		return nil, err
	}
	src := img.Bounds()
	if d := src.Dx() - src.Dy(); d > 0 {
		src = goimage.Rect(src.Min.X+d/2, src.Min.Y, src.Min.X+d/2+src.Dy(), src.Max.Y)
	} else if d < 0 {
		src = goimage.Rect(src.Min.X, src.Min.Y-d/2, src.Max.X, src.Min.Y-d/2+src.Dx())
	}
	for _, side := range []int{linkPictureSide, 192, 128} {
		w := min(side, src.Dx())
		dst := downscale(img, src, w, w)
		for _, q := range []int{88, 80, 70} {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: q}); err != nil {
				return nil, err
			}
			if buf.Len() <= linkPictureBudget {
				return buf.Bytes(), nil
			}
		}
	}
	return nil, errors.New("app: the picture does not fit a profile picture")
}

// ChronicleLinkAttachPictures attaches the full-size picture to every link
// that has none, for an export the owner has located. Reports how many it
// attached; none means no edition is published.
func (s *Service) ChronicleLinkAttachPictures(guildID string) (int, error) {
	if err := s.requireOwner(guildID); err != nil {
		return 0, err
	}
	amap, _ := s.loadAuthorMap(guildID)
	if amap == nil || amap.Dir == "" {
		return 0, fmt.Errorf("app: locate the export first (Migration, Locate the export)")
	}
	errNone := errors.New("none")
	n := 0
	err := s.publishNextTable(guildID, func(t *linkTable, _ chronicleManifest) error {
		for i := range t.Links {
			e := &t.Links[i]
			if e.Picture != "" {
				continue
			}
			if pic := s.ownerLinkPicture(guildID, amap, e.Author); pic != "" {
				e.Picture = pic
				n++
			}
		}
		if n == 0 {
			return errNone
		}
		return nil
	})
	if errors.Is(err, errNone) {
		return 0, nil
	}
	return n, err
}

// LinkLookPreview is what Use this name and picture offers.
type LinkLookPreview struct {
	Author int `json:"author"`
	// Name is the archive's name for the persona.
	Name string `json:"name"`
	// Picture is the picture offered, a data URI, or "" for none.
	Picture string `json:"picture,omitempty"`
	// Source: "owner" (the full-size picture the owner attached), "archive"
	// (the archive's small portrait) or "".
	Source string `json:"source,omitempty"`
	// PictureHash names the picture shown; Apply takes a picture only when
	// the one it reads then has this hash, so the member never gets a
	// picture they did not see (the table can change in between).
	PictureHash string `json:"pictureHash,omitempty"`
}

func pictureHash(uri string) string {
	if uri == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(uri))
	return hex.EncodeToString(sum[:])
}

// selfLink is the viewer's own link on author, or an error.
func (s *Service) selfLink(guildID string, author int) (chronicleManifest, resolvedLink, error) {
	m, _, ok := s.guildChronicle(guildID)
	if !ok {
		return m, resolvedLink{}, fmt.Errorf("app: this guild has no archive")
	}
	v := s.guildLinkView(guildID)
	l, ok := v.Links[author]
	if !ok || author < 0 || author >= len(m.Authors) {
		return m, resolvedLink{}, fmt.Errorf("app: that archived author has no link")
	}
	if l.KeyFpr != s.id.Fingerprint() {
		return m, resolvedLink{}, fmt.Errorf("app: only the member linked to this persona can use its name and picture")
	}
	return m, l, nil
}

// ChronicleLinkLookPreview is the name and picture the viewer may take from
// a persona linked to them.
func (s *Service) ChronicleLinkLookPreview(guildID string, author int) (LinkLookPreview, error) {
	m, l, err := s.selfLink(guildID, author)
	if err != nil {
		return LinkLookPreview{}, err
	}
	out := LinkLookPreview{Author: author, Name: m.Authors[author].Name}
	if pic, err := s.fetchLinkPicture(guildID, l.Entry.Picture); err == nil && pic != "" {
		out.Picture, out.Source = pic, "owner"
	} else if a := m.Authors[author].Avatar; a != "" {
		if clean, err := cleanImageURI(a); err == nil && validImageDataURI(clean, maxAvatarBytes) {
			out.Picture, out.Source = clean, "archive"
		}
	}
	out.PictureHash = pictureHash(out.Picture)
	return out, nil
}

// fetchLinkPicture fetches the owner's picture by its token and checks it as
// any picture a peer hands this device: within the profile's size, a PNG,
// JPEG, GIF or WebP by its own bytes, a sensible size by its header,
// stripped, and a valid profile picture after all that.
func (s *Service) fetchLinkPicture(guildID, token string) (string, error) {
	mt := linkPictureRe.FindStringSubmatch(token)
	if mt == nil {
		return "", errors.New("app: no picture")
	}
	plain, err := s.fetchLinkPictureBlob(guildID, mt[1], mt[2])
	if err != nil {
		return "", err
	}
	return linkPictureURI(plain)
}

// errLinkPictureSize is a blob larger than a profile picture can be.
var errLinkPictureSize = errors.New("app: the attached picture is larger than a profile picture")

// fetchLinkPictureBlob reads the attached picture's blob, from this device
// or from a member of the guild, and stops reading at the profile picture's
// limit: the token is the owner's, and nobody else's choice of blob may make
// the member download more than a profile picture's worth.
func (s *Service) fetchLinkPictureBlob(guildID, blobID, keys string) ([]byte, error) {
	keyBytes, err := b64url.DecodeString(keys)
	if err != nil || len(keyBytes) != attachKeysLen {
		return nil, fmt.Errorf("app: bad attachment key")
	}
	max := maxAvatarBytes + secretbox.Overhead
	ct, err := s.linkPictureCiphertext(guildID, blobID, max)
	if err != nil {
		return nil, err
	}
	var key [32]byte
	var nonce [24]byte
	copy(key[:], keyBytes[:32])
	copy(nonce[:], keyBytes[32:])
	plain, ok := secretbox.Open(nil, ct, &nonce, &key)
	if !ok {
		return nil, fmt.Errorf("app: attachment key invalid")
	}
	return plain, nil
}

func (s *Service) linkPictureCiphertext(guildID, blobID string, max int) ([]byte, error) {
	if ct, ok, err := s.store.GetAttachment(blobID); err == nil && ok {
		if len(ct) > max {
			return nil, errLinkPictureSize
		}
		return ct, nil
	}
	if s.store.BlobBanned(blobID) || s.host == nil {
		return nil, errNotFound
	}
	req, _ := json.Marshal(attachRequest{BlobID: blobID})
	for _, p := range s.host.Peers() {
		if !s.guildHasMember(guildID, s.presence(p).Fingerprint) {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
		abort, stop := context.WithCancel(ctx)
		got := 0
		ct, err := s.host.RequestAttachmentWatched(ctx, abort, p, req, func(n int) {
			if got += n; got > max+4 { // the 4-byte frame header, then the blob
				stop()
			}
		})
		stop()
		cancel()
		if err != nil || len(ct) == 0 || len(ct) > max {
			continue
		}
		if sum := sha256.Sum256(ct); hex.EncodeToString(sum[:]) != blobID {
			continue
		}
		_ = s.store.SaveAttachment(blobID, ct)
		return ct, nil
	}
	return nil, errNotFound
}

// linkPictureURI is the checks of fetchLinkPicture on the bytes.
func linkPictureURI(plain []byte) (string, error) {
	if len(plain) == 0 || len(plain) > maxAvatarBytes {
		return "", errors.New("app: the attached picture is over the profile picture's size")
	}
	asset, err := chronimport.CheckImage(plain, linkPictureMaxSide)
	if err != nil {
		return "", err
	}
	uri, err := cleanImageURI("data:image/" + asset.Subtype + ";base64," + base64.StdEncoding.EncodeToString(plain))
	if err != nil {
		return "", err
	}
	if !validImageDataURI(uri, maxAvatarBytes) {
		return "", errors.New("app: the attached picture is not a valid profile picture")
	}
	return uri, nil
}

// linkLookUndo is the one Undo, kept on this device.
type linkLookUndo struct {
	Guild  string `json:"guild"`
	Author int    `json:"author"`
	// Where the name went: "profile", "guild" or "" (not changed).
	Where   string `json:"where"`
	Picture bool   `json:"picture"`
	// What was there before, and what Apply set.
	PrevName   string `json:"prevName"`
	PrevAvatar string `json:"prevAvatar"`
	PrevNick   string `json:"prevNick"`
	SetNick    string `json:"setNick"`
	// Stamp is the profile's edit stamp right after Apply: any later
	// profile edit moves it, and the Undo is gone.
	Stamp int64 `json:"stamp"`
	At    int64 `json:"at"`
}

// ChronicleLinkUseLook applies the persona's name and/or picture. where is
// "profile" (the name everywhere), "guild" (the name only in this guild, as
// a nickname) or "" (keep the name); picture takes the preview's picture as
// the account's profile picture.
//
// pictureHash is the hash the preview gave for the picture shown; with
// picture, Apply refuses when the picture it reads now is another.
func (s *Service) ChronicleLinkUseLook(guildID string, author int, where string, picture bool, pictureHash string) error {
	if where != "" && where != "profile" && where != "guild" {
		return fmt.Errorf("app: choose where the name goes")
	}
	if where == "" && !picture {
		return fmt.Errorf("app: choose the name, the picture, or both")
	}
	pv, err := s.ChronicleLinkLookPreview(guildID, author)
	if err != nil {
		return err
	}
	if picture && pv.Picture == "" {
		return fmt.Errorf("app: this persona has no picture to use")
	}
	if picture && pv.PictureHash != pictureHash {
		return fmt.Errorf("app: the picture has changed since you saw it; open the preview again")
	}
	self := s.id.Fingerprint()
	cur := s.selfProfileFields()
	u := linkLookUndo{Guild: guildID, Author: author, Where: where, Picture: picture,
		PrevName: cur.Name, PrevAvatar: cur.Avatar, PrevNick: s.NickOf(guildID, self), At: time.Now().Unix()}
	if where == "guild" {
		if err := s.SetNickname(guildID, pv.Name); err != nil {
			return err
		}
		u.SetNick = s.NickOf(guildID, self)
	}
	var name, avatar *string
	if where == "profile" {
		name = &pv.Name
	}
	if picture {
		avatar = &pv.Picture
	}
	if name != nil || avatar != nil {
		if err := s.setOwnNameAvatar(name, avatar); err != nil {
			if where == "guild" {
				_ = s.SetNickname(guildID, u.PrevNick)
			}
			return err
		}
	}
	u.Stamp = s.profileStamp()
	raw, _ := json.Marshal(u)
	return s.store.SetSetting(linkLookUndoKey, string(raw))
}

// undoRecord is the Undo still good, or ok=false.
func (s *Service) undoRecord() (linkLookUndo, bool) {
	raw, _ := s.store.GetSetting(linkLookUndoKey)
	if raw == "" {
		return linkLookUndo{}, false
	}
	var u linkLookUndo
	if json.Unmarshal([]byte(raw), &u) != nil || u.Stamp != s.profileStamp() {
		return linkLookUndo{}, false
	}
	if u.Where == "guild" && s.NickOf(u.Guild, s.id.Fingerprint()) != u.SetNick {
		return linkLookUndo{}, false
	}
	return u, true
}

// LinkLookUndoView says whether there is an Undo, and for which persona.
type LinkLookUndoView struct {
	Available bool   `json:"available"`
	Guild     string `json:"guild,omitempty"`
	Author    int    `json:"author"`
}

// ChronicleLinkLookUndoable reports the Undo, if one is still good.
func (s *Service) ChronicleLinkLookUndoable() LinkLookUndoView {
	u, ok := s.undoRecord()
	if !ok {
		return LinkLookUndoView{Author: -1}
	}
	return LinkLookUndoView{Available: true, Guild: u.Guild, Author: u.Author}
}

// ChronicleLinkUndoLook puts back the name and picture Apply replaced. The
// record is cleared only for what was put back: if a part fails (the guild
// was left, say), the Undo stays for that part.
func (s *Service) ChronicleLinkUndoLook() error {
	u, ok := s.undoRecord()
	if !ok {
		_ = s.store.SetSetting(linkLookUndoKey, "")
		return fmt.Errorf("app: there is nothing to undo (the profile was edited since)")
	}
	var errs []error
	var name, avatar *string
	if u.Where == "profile" {
		name = &u.PrevName
	}
	if u.Picture {
		avatar = &u.PrevAvatar
	}
	if name != nil || avatar != nil {
		if err := s.setOwnNameAvatar(name, avatar); err != nil {
			errs = append(errs, err)
		} else {
			if u.Where == "profile" {
				u.Where = ""
			}
			u.Picture = false
		}
	}
	if u.Where == "guild" {
		if err := s.SetNickname(u.Guild, u.PrevNick); err != nil {
			errs = append(errs, err)
		} else {
			u.Where = ""
		}
	}
	if u.Where == "" && !u.Picture {
		return s.store.SetSetting(linkLookUndoKey, "")
	}
	// What is left can still be undone; the profile part just put back moved
	// the edit stamp, so the record follows it.
	u.Stamp = s.profileStamp()
	raw, _ := json.Marshal(u)
	_ = s.store.SetSetting(linkLookUndoKey, string(raw))
	return errors.Join(errs...)
}

// setOwnNameAvatar is SetProfile for the name and the picture alone: the
// same checks, the same cleaning, the same stamp and announcement, and no
// other field read or written.
func (s *Service) setOwnNameAvatar(name, avatar *string) error {
	set := map[string]string{}
	if avatar != nil {
		a, err := cleanImageURI(*avatar)
		if err != nil {
			return err
		}
		if a != "" && !validImageDataURI(a, maxAvatarBytes) {
			return fmt.Errorf("app: avatar must be a base64 png/jpeg/gif/webp data URI")
		}
		set["avatar_image"] = a
	}
	if name != nil {
		n, err := cleanDisplayName(*name)
		if err != nil {
			return err
		}
		set["display_name"] = strings.TrimSpace(n)
	}
	s.profileMu.Lock()
	for k, v := range set {
		if err := s.store.SetSetting(k, v); err != nil {
			s.profileMu.Unlock()
			return err
		}
	}
	s.bumpProfileStamp()
	s.profileMu.Unlock()
	s.announceProfileAll()
	s.tellOwnDevices()
	return nil
}
