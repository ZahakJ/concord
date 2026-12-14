package app

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/libp2p/go-libp2p/core/peer"
)

// The door (docs/PERSONAL-INVITES.md 2.9). An invite code is "anyone holding
// it may join"; a personal link carries the guild id and the host's address,
// which is all a plain join needs, so a leaked link that was revoked would
// still let a stranger in as a nobody. With the door set to "invited" a join
// is admitted only from an account the guild already seats (a join, a heal,
// another device of it) or by a verified personal redemption.
//
// The setting is a governance op, and a build that predates it ignores it.
// What makes such a build safe is a rule every build already enforces: only
// an account holding PermManageMembers may admit anyone. So the door may be
// set only while the owner is the only account holding that bit, and only
// while every one of the owner's own devices has said, in its hello, that it
// knows the door. Any other committer then refuses every join on any build,
// and the owner's own devices apply the rule. If the bit is granted to
// someone later (by an older client, or by hand), nothing can stop an older
// build honouring the grant; every client that knows the door then says the
// guild's door is open in effect, and so does the owner's.

const (
	doorInvited = "invited"
	// doorVersion is what this build sends in hello as Door: it applies the
	// door. Absent from an older build.
	doorVersion = 1

	doorRefusal = "this guild admits only people it invited; ask its owner for a personal invite"
	// doorNotHost: a personal redemption reached one of the owner's devices
	// that does not hold the guild's invite registry.
	doorNotHost = "this device does not host the guild's personal invites; ask the guild's host"
)

// guildDoor is the guild's door setting as folded from governance.
func (s *Service) guildDoor(guildID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.govState[guildID].Door
}

// doorAdmits is the door's rule for one join request on this device: the
// refusal, or "" when the request may go on to the gates after it. seated is
// whether the guild seats the requesting account; personal whether the
// request is a personal redemption, which pinvite.go verifies after this.
func (s *Service) doorAdmits(guildID, fpr string, personal bool) string {
	if s.guildDoor(guildID) != doorInvited {
		return ""
	}
	if fpr == s.effectiveOwner(guildID) || s.guildHasMember(guildID, fpr) {
		return ""
	}
	if !personal {
		return doorRefusal
	}
	if len(s.pinvRows(guildID)) == 0 {
		return doorNotHost
	}
	return ""
}

// DoorView is what the guild's settings and every member's client show of
// the door.
type DoorView struct {
	// Door is "" (anyone with an invite code) or "invited".
	Door string `json:"door"`
	// Holders are the accounts other than the owner holding the permission
	// to admit members, by name where this device knows one. Under an
	// invited door any of them is the door left open in effect.
	Holders []string `json:"holders,omitempty"`
	// Roles are the roles carrying that permission.
	Roles []DoorRole `json:"roles,omitempty"`
	// OpenInEffect: the door is invited and someone besides the owner may
	// admit anyone, on a build that ignores the setting.
	OpenInEffect bool `json:"openInEffect,omitempty"`
	// OldDevices are the owner's own devices that have not said they know
	// the door: on one, the owner's account would admit anyone. Only the
	// owner's own client fills it.
	OldDevices []string `json:"oldDevices,omitempty"`
	// CanSet: this device's account is the owner.
	CanSet bool `json:"canSet,omitempty"`
}

// DoorRole is a role that carries the permission to admit members.
type DoorRole struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// GuildDoor is the door as this device sees it.
func (s *Service) GuildDoor(guildID string) (DoorView, error) {
	s.mu.RLock()
	_, ok := s.guilds[guildID]
	st := s.govState[guildID]
	owner := s.effectiveOwnerLocked(guildID)
	s.mu.RUnlock()
	if !ok {
		return DoorView{}, fmt.Errorf("app: unknown guild %s", guildID)
	}
	v := DoorView{Door: st.Door, CanSet: s.id != nil && owner == s.id.Fingerprint()}
	for _, fpr := range doorHolders(st, owner) {
		name := s.ProfileName(fpr)
		if name == "" {
			name = fpr[:min(8, len(fpr))]
		}
		v.Holders = append(v.Holders, name)
	}
	for id, r := range st.Roles {
		if Permission(r.Perms).Has(PermManageMembers) {
			v.Roles = append(v.Roles, DoorRole{ID: id, Name: r.Name})
		}
	}
	sort.Slice(v.Roles, func(i, j int) bool { return v.Roles[i].Name < v.Roles[j].Name })
	v.OpenInEffect = st.Door == doorInvited && len(v.Holders) > 0
	if v.CanSet {
		v.OldDevices = s.ownDevicesWithoutDoor()
	}
	return v, nil
}

// doorHolders are the accounts other than the owner that hold
// PermManageMembers and are not out of the guild.
func doorHolders(st GuildState, owner string) []string {
	var out []string
	for fpr := range st.MemberRoles {
		if fpr == owner || st.Removed[fpr] || st.Banned[fpr] {
			continue
		}
		if st.Can(owner, fpr, PermManageMembers) {
			out = append(out, fpr)
		}
	}
	sort.Strings(out)
	return out
}

// SetGuildDoor sets the door. "invited" is refused unless doorPrecondition
// holds. Opening it again needs nothing.
func (s *Service) SetGuildDoor(guildID, door string) error {
	if door != "" && door != doorInvited {
		return errors.New("app: the door is open or invited")
	}
	v, err := s.GuildDoor(guildID)
	if err != nil {
		return err
	}
	if !v.CanSet {
		return errors.New("app: only the guild's owner sets its door")
	}
	if door == doorInvited {
		if err := doorPrecondition(v); err != nil {
			return err
		}
	}
	if v.Door == door {
		return nil
	}
	return s.issueGovOp(guildID, govOp{Type: "door", Name: door})
}

// doorPrecondition is what must hold before the door is shut: the owner is
// the only account that may admit members, and every one of the owner's
// devices knows the door.
func doorPrecondition(v DoorView) error {
	if len(v.Holders) > 0 {
		return fmt.Errorf("app: %s can also admit members, so the door would stay open on their devices; take that permission out of %s first",
			strings.Join(v.Holders, ", "), roleNames(v.Roles))
	}
	if len(v.OldDevices) > 0 {
		return fmt.Errorf("app: %s has not run a version that knows the door, and would let anyone in; open Concord on it once, or unlink it",
			strings.Join(v.OldDevices, ", "))
	}
	return nil
}

func roleNames(rs []DoorRole) string {
	if len(rs) == 0 {
		return "their roles"
	}
	names := make([]string, len(rs))
	for i, r := range rs {
		names[i] = r.Name
	}
	return strings.Join(names, ", ")
}

// DoorTakeAdmitFromRoles takes the permission to admit members out of every
// role that carries it, the step SetGuildDoor asks for. Kicking and banning
// ride the same bit (govstate.go), so for as long as the door is invited
// they are the owner's alone; the settings page says so before this runs.
func (s *Service) DoorTakeAdmitFromRoles(guildID string) error {
	v, err := s.GuildDoor(guildID)
	if err != nil {
		return err
	}
	if !v.CanSet {
		return errors.New("app: only the guild's owner sets its door")
	}
	s.mu.RLock()
	st := s.govState[guildID]
	var roles []Role
	for _, r := range st.Roles {
		if Permission(r.Perms).Has(PermManageMembers) {
			roles = append(roles, r)
		}
	}
	s.mu.RUnlock()
	for _, r := range roles {
		if _, err := s.UpsertRole(guildID, r.ID, r.Name, r.Color, Permission(r.Perms)&^PermManageMembers, r.Position); err != nil {
			return err
		}
	}
	return nil
}

// ---- the owner's devices ----

const doorCapsKey = "door_caps"

// doorCapsState is the door capability each of this account's devices last
// said in a hello, by peer id, kept across restarts.
type doorCapsState struct {
	mu   sync.Mutex
	caps map[string]int
	read bool
}

func (s *Service) loadDoorCapsLocked() {
	if s.doorCaps.read {
		return
	}
	s.doorCaps.read = true
	s.doorCaps.caps = map[string]int{}
	if s.store == nil {
		return
	}
	if raw, err := s.store.GetSetting(doorCapsKey); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &s.doorCaps.caps)
	}
}

// noteOwnDoorCap records what one of this account's devices said.
func (s *Service) noteOwnDoorCap(device string, door int) {
	if device == "" {
		return
	}
	s.doorCaps.mu.Lock()
	defer s.doorCaps.mu.Unlock()
	s.loadDoorCapsLocked()
	if s.doorCaps.caps[device] == door {
		return
	}
	s.doorCaps.caps[device] = door
	if s.store != nil {
		if b, err := json.Marshal(s.doorCaps.caps); err == nil {
			_ = s.store.SetSetting(doorCapsKey, string(b))
		}
	}
}

// ownDevicesWithoutDoor names this account's other devices, not unlinked,
// that have not said they know the door. One never heard from since this
// build counts: it is the device that would let anyone in. The original
// device (the account key) is one of them unless it is this one.
func (s *Service) ownDevicesWithoutDoor() []string {
	s.doorCaps.mu.Lock()
	s.loadDoorCapsLocked()
	caps := make(map[string]int, len(s.doorCaps.caps))
	for k, v := range s.doorCaps.caps {
		caps[k] = v
	}
	s.doorCaps.mu.Unlock()
	var self peer.ID
	if s.host != nil {
		self = s.host.PeerID()
	}
	var out []string
	check := func(pub []byte, name string) {
		id, ok := devicePeerID(pub)
		if !ok || id == self || caps[id.String()] >= doorVersion {
			return
		}
		out = append(out, name)
	}
	accountKey := hex.EncodeToString(s.id.PublicKey())
	check(s.id.PublicKey(), "Your original device")
	for _, r := range s.deviceRegistry() {
		if r.Revoked > 0 || r.Key == accountKey {
			continue
		}
		raw, err := hex.DecodeString(r.Key)
		if err != nil {
			continue
		}
		name := r.Name
		if name == "" {
			name = "A device of yours"
		}
		check(raw, name)
	}
	return out
}

// DoorSummary is the door for the guild list, cheaply: the setting, and
// whether it is open in effect. On the owner's client a device of his on a
// build that does not know the door counts too, since that device admits
// anyone.
func (s *Service) DoorSummary(guildID string) (door string, openInEffect bool) {
	s.mu.RLock()
	st := s.govState[guildID]
	owner := s.effectiveOwnerLocked(guildID)
	s.mu.RUnlock()
	if st.Door != doorInvited {
		return st.Door, false
	}
	if len(doorHolders(st, owner)) > 0 {
		return st.Door, true
	}
	if s.id != nil && owner == s.id.Fingerprint() && len(s.ownDevicesWithoutDoor()) > 0 {
		return st.Door, true
	}
	return st.Door, false
}
