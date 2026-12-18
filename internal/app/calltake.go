package app

import (
	"errors"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Moving a call between this account's own devices ("Switch here").
//
// The device taking the call joins it first and, once it is connected to
// somebody, asks the account's other devices to hand it over. The request
// travels the Notes self-group, whose only members are this account's
// devices, so nobody else learns of it and nobody else can send it. A device
// in that call hears it as a "take" on its voice presence feed, raised here
// and never accepted off the voice topic (watchVoice), and its page leaves
// with the goodbye reason "moved".

// callTakeWindow bounds how old (or how far ahead) a request may be. A Notes
// message can arrive again much later, on catch-up; a stale one must not hang
// up a call this device joined since.
const callTakeWindow = 30 * time.Second

var errNoDeviceSync = errors.New("app: no device sync to reach the account's other devices")

// TakeCall asks this account's other devices to leave channelID's call, which
// this device has joined.
func (s *Service) TakeCall(channelID string) error {
	if channelID == "" || !s.InVoiceRoom(channelID) {
		return errors.New("app: not in that call")
	}
	notes, ok := s.findNotesDM()
	if !ok {
		return errNoDeviceSync
	}
	if err := s.mintBarred(notes.ID); err != nil {
		return err
	}
	s.publishMeta(notes.GroupID, guildMeta{
		Type:      "call_take",
		ChannelID: channelID,
		Device:    s.host.PeerID().String(),
		At:        time.Now().UnixMilli(),
	})
	return nil
}

// applyCallTake is a take request from another device of this account
// (authenticated in receiveGuildMeta). If this node is in that call, and the
// device it names is in the call too, this node's pages hear a "take" naming
// that device, and the page holding the call leaves.
func (s *Service) applyCallTake(channelID, device string, at int64) {
	now := time.Now()
	if at <= 0 || now.Sub(time.UnixMilli(at)).Abs() > callTakeWindow {
		return
	}
	if channelID == "" || !s.InVoiceRoom(channelID) {
		return
	}
	// The device taking the call must be one of ours and must be in that
	// call by this node's own roster: it joins before it asks. A take that
	// names nobody we know, or a device not in the room, moves nothing.
	p, err := peer.Decode(device)
	if err != nil || !s.ownDevice(p) || !s.inVoiceRoster(channelID, p) {
		return
	}
	s.emitVoicePresence(p.String(), s.Fingerprint(), channelID, "take", "", "")
}
