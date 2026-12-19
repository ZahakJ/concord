package bridge

import (
	"encoding/base64"
	"fmt"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/transport"
)

// OffGridView is Settings → Off-grid links: every link, and the guilds in
// which a member was seen a commit behind.
type OffGridView struct {
	Links    []transport.LinkView   `json:"links"`
	Stranded []appsvc.StrandedGuild `json:"stranded"`
}

// OffGrid lists the links with their status and outboxes.
func (b *Bridge) OffGrid() (OffGridView, error) {
	svc, err := b.service()
	if err != nil {
		return OffGridView{}, err
	}
	return OffGridView{Links: svc.OffGrid().Links(), Stranded: svc.OffGridStranded()}, nil
}

// SetLinkEnabled is the per-link switch. This, and nothing else, starts a
// link.
func (b *Bridge) SetLinkEnabled(name string, on bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.OffGrid().SetEnabled(name, on)
}

// ExportLink takes a manual link's outbox as a base64 pack for the page to
// save. Empty when there is nothing to carry.
func (b *Bridge) ExportLink(name string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	frames, err := svc.OffGrid().Export(name)
	if err != nil || len(frames) == 0 {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(transport.EncodePack(frames)), nil
}

// ImportLinkPack reads a carried pack (base64) and reports how many frames it
// held. Every frame goes through the same checks as one off the air: a frame
// that is not sealed for a guild of this account is dropped unread.
func (b *Bridge) ImportLinkPack(packB64 string) (int, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	raw, err := base64.StdEncoding.DecodeString(packB64)
	if err != nil {
		return 0, err
	}
	if !svc.OffGrid().Running("file") {
		return 0, fmt.Errorf("switch on the file link to read a file")
	}
	frames, err := transport.DecodePack(raw)
	if err != nil {
		return 0, err
	}
	for _, f := range frames {
		svc.OffGrid().Receive("file", f)
	}
	return len(frames), nil
}
