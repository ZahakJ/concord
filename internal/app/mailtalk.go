package app

import (
	"time"

	cnet "github.com/ZahakJ/concord/internal/net"
)

// mailtalk.go reads the mailbox often while a conversation runs through it.
//
// Two devices with no full connection to each other (none at all, or only a
// metered relay, which gossipsub does not publish over) have the mailbox as
// their only way to talk, and it is read once a minute, or every three with
// nobody looking. Both people are online, both typing, and each gets the other
// in batches: a minute of messages at once, landing above the newer ones
// already on screen. A guild often hides it, since a member connected to both
// passes messages on; a direct conversation has nobody to do that.
//
// So a mailbox in use is read every few seconds until it has been quiet for a
// while. In use means that MLS read a message out of it, or, for a shorter
// time, that we left a direct message for somebody none of whose devices we
// are connected to: an answer would come back the same way. The first message
// after a silence still waits for the ordinary sweep.
//
// This shortens the wait. It does not make the connection that is missing.

const (
	// mailTalkEvery is how often a mailbox in use is read.
	mailTalkEvery = 5 * time.Second
	// mailTalkFor is how long it stays in use after a message came out of it.
	mailTalkFor = 3 * time.Minute
	// mailTalkAnswer is how long it is in use after we left a message for
	// somebody else. Shorter, because that person may simply be away.
	mailTalkAnswer = time.Minute
)

// noteMailTalk marks the mailbox as in use for d from now, or for as long as
// it already was if that is longer.
func (s *Service) noteMailTalk(d time.Duration) {
	s.mailTalkMu.Lock()
	if s.mailTalkLeft() < d {
		// Wall time: the other clock stops while the machine sleeps.
		s.mailTalkUntil = time.Now().Round(0).Add(d)
	}
	s.mailTalkMu.Unlock()
	s.kickMailTalk()
}

// mailTalkLeft is how long the mailbox still counts as in use. Nothing sets
// more than mailTalkFor: more than that left means the clock was set back. The
// caller holds mailTalkMu.
func (s *Service) mailTalkLeft() time.Duration {
	left := time.Until(s.mailTalkUntil)
	if left < 0 || left > mailTalkFor {
		return 0
	}
	return left
}

// kickMailTalk has the loop look again at whether the mailbox is in use.
func (s *Service) kickMailTalk() {
	select {
	case s.mailTalkKick <- struct{}{}:
	default: // it is about to look anyway
	}
}

// mailTalking reports whether the mailbox is in use. Not on a phone whose app
// is off the screen: a request every few seconds is what keeps its radio up
// (background.go). Coming back kicks the loop (SetBackground).
func (s *Service) mailTalking() bool {
	off := s.backgrounded()
	s.mailTalkMu.Lock()
	defer s.mailTalkMu.Unlock()
	if off && (cnet.OnMobile() || s.mailTalkPhone) {
		return false
	}
	return s.mailTalkLeft() > 0
}

func (s *Service) mailTalkPause() time.Duration {
	s.mailTalkMu.Lock()
	defer s.mailTalkMu.Unlock()
	if s.mailTalkPace > 0 {
		return s.mailTalkPace
	}
	return mailTalkEvery
}

// answerComesByMail reports whether a reply to what we send in this
// conversation can only reach us through the mailbox: it is a direct one, and
// online (device keys) holds no device of anybody in it but ourselves.
func (s *Service) answerComesByMail(guildID string, creds [][]byte, online map[string]bool) bool {
	s.mu.RLock()
	g := s.guilds[guildID]
	direct := g != nil && g.Kind == "dm"
	s.mu.RUnlock()
	if !direct {
		return false
	}
	others := false
	for _, cred := range creds {
		if accountFingerprintOf(cred) == s.id.Fingerprint() {
			continue // our own other devices do not answer us
		}
		if online[string(mailboxKeyOf(cred))] {
			return false
		}
		others = true
	}
	return others
}

// runMailTalkLoop sleeps until the mailbox comes into use, then reads it every
// mailTalkEvery until it no longer is. A node still being read, one that does
// not answer perhaps, is passed over and holds up no other.
func (s *Service) runMailTalkLoop() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.mailTalkKick:
		}
		for s.mailTalking() {
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(s.mailTalkPause()):
			}
			if !s.mailTalking() {
				break
			}
			for _, node := range s.mailboxNodes() {
				if mu := s.mbxDrainLock(node); mu.TryLock() {
					go func() {
						defer mu.Unlock()
						s.drainMailboxLocked(node)
					}()
				}
			}
		}
	}
}
