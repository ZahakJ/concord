package bridge

import (
	"context"
	"fmt"
	"net/http"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// FileEndpoints is the service behind the large-file endpoints
// (httpapi/files.go): it checks the ticket and serves the file.
func (b *Bridge) FileEndpoints() (interface {
	ServeFileIngest(w http.ResponseWriter, r *http.Request)
	ServeFileRead(w http.ResponseWriter, r *http.Request)
}, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc, nil
}

// BeginFileIngest opens the ingest endpoint for one large file; the answer
// is the ticket for POST /files/ingest?t=<ticket>.
func (b *Bridge) BeginFileIngest(size int64, mime, name string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.BeginFileIngest(size, mime, name)
}

// BeginSharedFileIngest opens the ingest endpoint for a file another app
// shared in, with no tap inside Concord: held to the store's ceiling, and
// refused past it with an error naming the tap it needs.
func (b *Bridge) BeginSharedFileIngest(size int64, mime, name string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.BeginSharedFileIngest(size, mime, name)
}

// SharedIngestRoom is how large a file may still be shared in with no tap.
func (b *Bridge) SharedIngestRoom() (int64, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.SharedIngestRoom(), nil
}

// ResumeLargeFile goes on with a large file's download without a tap (the
// card's own retry once the sender is back): held to the store's ceiling
// unless the person tapped for that file before.
func (b *Bridge) ResumeLargeFile(channelID, token string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DownloadLargeFileAs(channelID, token, false)
}

// SendStagedFile sends a file the ingest endpoint staged. mode is "clean",
// "asis" or "droptext", as for SendFile, SendFileAsIs, SendFileWithoutText.
func (b *Bridge) SendStagedFile(channelID, stagedID, mode, text, replyTo, dir string, sendID ...string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	id := ""
	if len(sendID) > 0 {
		id = sendID[0]
	}
	_, err = svc.SendStagedFile(channelID, stagedID, mode, text, replyTo, dir, id)
	return err
}

// PrepareAttachment cleans and seals one attachment of an album without
// sending it, and returns the id SendAlbum names it by (see app/album.go).
func (b *Bridge) PrepareAttachment(item appsvc.AttachmentItem) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.PrepareAttachment(item)
}

// DiscardPreparedAttachment lets go of a prepared attachment that will not be
// sent.
func (b *Bridge) DiscardPreparedAttachment(id string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	svc.DiscardPreparedAttachment(id)
	return nil
}

// SendAlbum sends prepared attachments and staged large files, in order,
// with one caption, as one message, and returns its id.
func (b *Bridge) SendAlbum(channelID string, parts []appsvc.AlbumPart, text, replyTo, dir, sendID string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	m, err := svc.SendAlbum(channelID, parts, text, replyTo, dir, sendID)
	if err != nil {
		return "", err
	}
	return m.ID, nil
}

// DiscardStagedFile drops a staged file that will not be sent.
func (b *Bridge) DiscardStagedFile(stagedID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	svc.DiscardStagedFile(stagedID)
	return nil
}

// FileReadTicket opens the read endpoint for a large file a message in
// channelID carries: GET /files/read?t=<ticket>.
func (b *Bridge) FileReadTicket(channelID, token string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.FileReadTicket(channelID, token)
}

// DownloadLargeFile starts or resumes pulling a large file.
func (b *Bridge) DownloadLargeFile(channelID, token string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DownloadLargeFile(channelID, token)
}

// botDownloadLargeFile is DownloadLargeFile for a bot: not the person's
// tap, so held to the store's ceiling.
func (b *Bridge) botDownloadLargeFile(channelID, token string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DownloadLargeFileAs(channelID, token, false)
}

// LargeFileStatus reports where a large file stands on this device.
func (b *Bridge) LargeFileStatus(token string) (appsvc.LargeFileState, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LargeFileState{}, err
	}
	return svc.LargeFileStatus(token)
}

// LargeFileCeiling is the space kept for large files, in bytes.
func (b *Bridge) LargeFileCeiling() (int64, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.LargeFileCeiling(), nil
}

// LargeFileLimit is the largest file this device could send now, in bytes:
// what the page shows as the limit, never more than the device can hold.
func (b *Bridge) LargeFileLimit() (int64, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	return svc.LargeFileLimit(), nil
}

// LargeFileLimits is how large a file this device could send now, for a
// file stored once and for a video, which is on disk twice while it is
// cleaned.
func (b *Bridge) LargeFileLimits() (appsvc.LargeFileLimits, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.LargeFileLimits{}, err
	}
	return svc.LargeFileLimits(), nil
}

// SetLargeFileCeiling sets the space kept for large files; 0 is the default.
func (b *Bridge) SetLargeFileCeiling(n int64) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetLargeFileCeiling(n)
}

// PauseLargeFile stops a download; what came stays.
func (b *Bridge) PauseLargeFile(token string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.PauseLargeFile(token)
}

// RemoveLargeFile takes a received large file off this device.
func (b *Bridge) RemoveLargeFile(token string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RemoveLargeFile(token)
}

// LargeTransfers lists the large files moving to and from this device.
func (b *Bridge) LargeTransfers() ([]appsvc.LargeTransfer, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	out := svc.LargeTransfers()
	if out == nil {
		out = []appsvc.LargeTransfer{}
	}
	return out, nil
}

// CanSaveLargeFile reports whether SaveLargeFile has a dialog to open (the
// desktop window); elsewhere the page saves from the read endpoint.
func (b *Bridge) CanSaveLargeFile() bool { return b.PickSaveFile != nil }

// SaveLargeFile asks where to save a large file (the native dialog, named
// name made safe) and writes it there. It answers the path written, or ""
// when the person backed out.
func (b *Bridge) SaveLargeFile(channelID, token, name string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	if b.PickSaveFile == nil {
		return "", fmt.Errorf("bridge: no save dialog on this device")
	}
	path, err := b.PickSaveFile("Save file", appsvc.SafeFileName(name))
	if err != nil || path == "" {
		return "", err
	}
	ctx, cancel := context.WithTimeout(b.ctx, 6*time.Hour)
	defer cancel()
	if err := svc.SaveLargeFileTo(ctx, channelID, token, path); err != nil {
		return "", err
	}
	return path, nil
}

// ConnectionMetered reports whether this device's connection is billed.
func (b *Bridge) ConnectionMetered() (bool, error) {
	svc, err := b.service()
	if err != nil {
		return false, err
	}
	return svc.ConnectionMetered(), nil
}
