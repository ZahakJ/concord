package bridge

import (
	"net/http"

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

// SetLargeFileCeiling sets the space kept for large files; 0 is the default.
func (b *Bridge) SetLargeFileCeiling(n int64) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetLargeFileCeiling(n)
}
