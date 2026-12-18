package bridge

import (
	"encoding/json"
	"errors"
)

// DeclineCall says no to a DM call ringing on this node, from outside the
// page: the phone's native incoming-call notification, which rings while the
// page is asleep or gone. It sends what the page's Decline sends
// (lib/callflow.js declineBlob) to every node of the others heard in the
// room, so the caller's ring stops on the same beat as ours.
//
// Only a DM channel, and only to nodes the room's presence named (the same
// table the page reads, voiceseen.go). Nothing here joins, opens media or
// reads anything private; it answers while the App Lock gate is closed for
// that reason, as the notification it serves does.
func (b *Bridge) DeclineCall(channelID string) error {
	nc, err := b.NotifyContext()
	if err != nil {
		return err
	}
	if _, ok := nc.DMs[channelID]; !ok {
		return errors.New("not a direct-message call")
	}
	svc, err := b.service()
	if err != nil {
		return err
	}
	blob, _ := json.Marshal(map[string]string{"decline": channelID})
	self := svc.PeerID()
	v := b.voice()
	v.mu.Lock()
	to := declineTargets(v.seen[channelID], self, nc.Self)
	v.mu.Unlock()
	var first error
	for _, pid := range to {
		if err := svc.RelaySignal(pid, blob); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// declineTargets is who in a room hears a decline: every node heard there
// that is neither this node nor another device of this account (a device of
// ours that answered is not the caller).
func declineTargets(room map[string]*seenPeer, selfPeer, selfFpr string) []string {
	var to []string
	for from, e := range room {
		if from != selfPeer && e.fingerprint != selfFpr {
			to = append(to, from)
		}
	}
	return to
}
