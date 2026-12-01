package bridge

import "errors"

// DmClient serves the DM slice (DM-SLICE §2, §6). Stub: the API only.
type DmClient struct{ b *Bridge }

// DmHooks are the DM slice's events.
type DmHooks struct {
	Changed        func(conv string, rev int64, fresh bool)
	Typing         func(conv string, on bool)
	SessionStarted func(via string)
	SessionEnded   func(why string)
}

// DmPicture is a re-encoded picture.
type DmPicture struct {
	JPEG []byte
	W, H int
}

var errDmStub = errors.New("error")

// Dm is the bridge's DM client.
func (b *Bridge) Dm() *DmClient {
	b.dmOnce.Do(func() { b.dmc = &DmClient{b: b} })
	return b.dmc
}

func (d *DmClient) SetOptIn(on bool)                   {}
func (d *DmClient) Grant(slotID, u []byte) error       { zero(u); return errDmStub }
func (d *DmClient) EndLease()                          {}
func (d *DmClient) Lease() bool                        { return false }
func (d *DmClient) MaxText() int                       { return 0 }
func (d *DmClient) ConversationsJSON() (string, error) { return "", errDmStub }
func (d *DmClient) PageJSON(conv, before string, limit int) (string, error) {
	return "", errDmStub
}
func (d *DmClient) SendJSON(conv, text, replyTo, dir, sendID string) (string, error) {
	return "", errDmStub
}
func (d *DmClient) MarkRead(conv string, atMs int64) error { return errDmStub }
func (d *DmClient) Typing(conv string, on bool) error      { return errDmStub }
func (d *DmClient) Thumb(conv, msg string, index int) (DmPicture, error) {
	return DmPicture{}, errDmStub
}
func (d *DmClient) Image(conv, msg string, index int) (DmPicture, error) {
	return DmPicture{}, errDmStub
}
func (d *DmClient) SetHooks(h *DmHooks) {}
