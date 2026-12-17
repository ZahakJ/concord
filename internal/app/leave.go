package app

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/crypto/mls"
)

// leave.go tells the rest of a guild that somebody walked out.
//
// Leaving used to be purely local: the leaver's device dropped its copy and
// went quiet, and the leaf stayed in the tree on the theory that a silent leaf
// harms nobody. It harmed the roster. Everyone else kept listing the leaver as a
// member, online by presence, forever; group keys kept being encrypted to a
// device that had said it wanted out; and nobody was told. So the leaver now
// says so on the guild's meta lane before going quiet, posts the line everyone
// sees, and one member who may commit removals takes the leaf out.

// announceLeave is the leaver's half. Called with the guild still tracked.
func (s *Service) announceLeave(guildID string, groupID []byte, firstChannel string) {
	if firstChannel != "" {
		s.sendSystem(firstChannel, "left the guild")
	}
	s.publishMeta(groupID, guildMeta{Type: "member_left", Fingerprint: s.id.Fingerprint()})
}

// handleMemberLeft is everyone else's half. MLS authenticated the sender, so the
// leaf to remove is exactly the one that spoke — one device, not the account: a
// person leaving on their laptop has not left on their phone.
//
// Exactly one committer should act, because two commits at one epoch fork the
// group (DESIGN §7.5). The guild's owner does it if they are here; otherwise
// the online committer whose fingerprint sorts first, a choice every peer that
// sees the same peers makes the same way.
func (s *Service) handleMemberLeft(guildID string, senderCred []byte, leaf uint32, key []byte) {
	actor := accountFingerprintOf(senderCred)
	if actor == "" || actor == s.id.Fingerprint() || !s.canManageMembers(guildID) {
		return
	}
	if !s.leaveRemoverIsMe(guildID) {
		return
	}
	go func() {
		_ = s.removeLeaver(guildID, senderCred, leaf, key)
		s.emitGuildUpdate()
	}()
}

// removeLeaver takes out the leaf that announced its own leave, by its index
// and key: the credential alone could name another leaf that carries the
// same bytes. The guards are RemoveMember's.
func (s *Service) removeLeaver(guildID string, senderCred []byte, leaf uint32, key []byte) error {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok || len(key) == 0 {
		return nil
	}
	if !s.canManageMembers(guildID) {
		return nil
	}
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	if accountFingerprintOf(senderCred) == s.effectiveOwner(guildID) {
		return nil
	}
	err := s.publishLeafRemoval(g.GroupID, leaf, key)
	if errors.Is(err, mls.ErrLeafChanged) {
		return nil
	}
	return err
}

// leaveRemoverIsMe decides whether this device is the one that removes a leaver.
func (s *Service) leaveRemoverIsMe(guildID string) bool {
	me := s.id.Fingerprint()
	owner := s.effectiveOwner(guildID)
	if owner == me {
		return true
	}
	online := s.authorizedCommittersOnline(guildID)
	fprs := []string{me}
	for _, p := range online {
		fpr := s.presence(p).Fingerprint
		if fpr == owner {
			return false // the owner is here and will do it
		}
		fprs = append(fprs, fpr)
	}
	sort.Strings(fprs)
	return fprs[0] == me
}

// Leaving is also the account's decision, not one device's: a person who
// leaves a guild on their desktop has not chosen to stay in it on their phone,
// and the phone carrying on (posting as them, receiving everything) is the
// opposite of what they asked for. The account's other devices follow a leave
// two ways: live, by hearing the leaving device's own member_left frame on the
// guild's meta lane, and on the next hello, which lists the guilds a device
// has left and when, for a device that was offline at the time.

// leftGuildsFor lists the guilds this device left, with when, for a device of
// our own account; nil for anyone else.
func (s *Service) leftGuildsFor(p peer.ID) map[string]int64 {
	if !s.ownDevice(p) {
		return nil
	}
	left, err := s.store.LeftGuildsSince()
	if err != nil || len(left) == 0 {
		return nil
	}
	return left
}

// arrivalsFor stamps each guild we offer a device of ours with when it
// arrived here, so a device that left it can tell a rejoin from a leftover.
func (s *Service) arrivalsFor(p peer.ID) map[string]int64 {
	if !s.ownDevice(p) {
		return nil
	}
	out := map[string]int64{}
	for _, g := range s.Guilds() {
		if at := s.guildArrivedNano(g.ID); at > 0 {
			out[g.ID] = at
		}
	}
	return out
}

// followSiblingLeaves leaves every guild another device of ours left after
// this device had it. A guild that arrived here after that leave is a rejoin
// on this device and stays.
func (s *Service) followSiblingLeaves(from peer.ID, left map[string]int64) {
	if len(left) == 0 || !s.ownDevice(from) {
		return
	}
	for guildID, at := range left {
		if at <= 0 {
			continue
		}
		if s.guildArrivedNano(guildID) > leftEnd(at) {
			continue
		}
		s.leaveWithSibling(guildID)
	}
}

// leftEnd is the latest moment a leave stamped at (whole unix seconds) can
// have happened, in unix nanoseconds: an arrival is only "after the leave"
// when it is after the whole of that second.
func leftEnd(at int64) int64 { return (at + 1) * int64(time.Second) }

// leaveWithSibling leaves a guild because another device of this account did.
// No "left the guild" line: the account already said so once, from the device
// the person actually used. The member_left frame does go out, because it is
// what has a committer take THIS device's leaf out.
func (s *Service) leaveWithSibling(guildID string) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	isGuild := ok && g.Kind == ""
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !isGuild {
		return
	}
	if s.EvictedFrom(guildID) == "" {
		s.announceLeave(guildID, groupID, "")
	}
	_ = s.deleteGuildLocal(guildID)
}

// LeaveForGood leaves a guild or a direct message for real, 1:1 included:
// it says so to the members (so whoever may commit removals takes this
// account out of the group) and drops the conversation and its history here.
// LeaveGuild only hides a 1:1 DM, which keeps the membership; an agent
// declining a chat, or a pairing that was cancelled, must not.
func (s *Service) LeaveForGood(guildID string) error {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	isDM := ok && g.Kind == "dm"
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	if !isDM {
		return s.LeaveGuild(guildID)
	}
	if !isNotesGuild(*g, s.PublicKey()) {
		s.publishMeta(groupID, guildMeta{Type: "member_left", Fingerprint: s.id.Fingerprint()})
	}
	return s.deleteGuildLocal(guildID)
}

// LeaveGuildQuietly leaves a guild as LeaveGuild does, without the "left
// the guild" line: for a bridge whose mirror the owner ended (DISCORD-BRIDGE
// 14.1), so it stops being listed as a member, and the guild, now ordinary,
// gets no line about the mirror's machinery. The member_left frame still
// goes out, so the owner's device takes the bridge's leaf out.
func (s *Service) LeaveGuildQuietly(guildID string) error {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	isGuild := ok && g.Kind == ""
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	if !isGuild {
		return fmt.Errorf("app: %s is not a guild", guildID)
	}
	if s.EvictedFrom(guildID) == "" {
		s.announceLeave(guildID, groupID, "")
	}
	return s.deleteGuildLocal(guildID)
}
