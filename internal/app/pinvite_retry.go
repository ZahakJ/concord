package app

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// When the invite's host is not reachable (PERSONAL-INVITES 4.6).
//
// Redemption needs the host online. If the dial fails, the joiner keeps the
// code in the sealed store, never in plain settings, as a "waiting" record,
// says the host is not reachable and that Concord will finish joining as soon
// as it is, and tries again with backoff and whenever the app comes back to
// the foreground. A refusal ends the wait and forgets the code.

const (
	pinvJoinWaiting = "waiting"
	pinvJoinFailed  = "failed"
)

// errPinvHostUnreachable marks a redemption that never reached the host, as
// against one the host refused.
var errPinvHostUnreachable = errors.New("the guild's host is not reachable")

// pinvRetryFirst and pinvRetryMax bound the wait between attempts; a test
// shortens the first.
var (
	pinvRetryFirst = 20 * time.Second
	pinvRetryMax   = 5 * time.Minute
)

// holdForHost keeps a code whose host did not answer, to be tried again.
// An invite this account has already redeemed keeps its record.
func (s *Service) holdForHost(code string, ic inviteCode, iid string) {
	// Already waiting: the loop's own attempt failed again, and its backoff
	// stands. Already redeemed: that record stands.
	if prev, ok := s.pinvJoinFor(ic.GuildID, iid); ok && prev.State != pinvJoinFailed {
		return
	}
	j := pinvJoin{
		Guild: ic.GuildID, GuildName: ic.GuildName, IID: iid, Host: ic.OwnerID, HostAddrs: ic.OwnerAddr,
		Bootstrap: ic.Bootstrap, State: pinvJoinWaiting, Code: code, At: time.Now().Unix(),
	}
	if s.savePinvJoin(j) != nil {
		return
	}
	s.kickPinvRetry()
	s.emitGuildUpdate()
}

func (s *Service) kickPinvRetry() {
	s.pinvRetryOnce.Do(func() { s.pinvRetryKick = make(chan struct{}, 1) })
	select {
	case s.pinvRetryKick <- struct{}{}:
	default:
	}
}

// runPinvRetryLoop tries waiting invites again until they are redeemed or
// refused.
func (s *Service) runPinvRetryLoop() {
	s.pinvRetryOnce.Do(func() { s.pinvRetryKick = make(chan struct{}, 1) })
	wait := pinvRetryFirst
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.bgWakeCh():
			wait = pinvRetryFirst
		case <-s.pinvRetryKick:
			wait = pinvRetryFirst
			// The attempt that just failed is the one that queued this;
			// the next is a wait away.
			continue
		case <-time.After(s.bgPace(wait)):
		}
		if s.retryWaitingInvites() {
			wait = min(2*wait, pinvRetryMax)
		} else {
			wait = pinvRetryFirst
		}
	}
}

// retryWaitingInvites tries each waiting invite once, and reports whether
// any is still waiting.
func (s *Service) retryWaitingInvites() (waiting bool) {
	for _, j := range s.pinvJoins() {
		if j.State != pinvJoinWaiting || j.Code == "" {
			continue
		}
		_, err := s.JoinPersonalInvite(j.Code)
		switch {
		case err == nil:
		case errors.Is(err, errPinvHostUnreachable):
			waiting = true
		default:
			// Refused: used, cancelled, expired, invalid. The code is
			// worth nothing now and is not kept.
			j.State, j.Code, j.Reason = pinvJoinFailed, "", pinvReasonOf(err)
			_ = s.savePinvJoin(j)
			s.emitGuildUpdate()
		}
	}
	return waiting
}

// hostUnreachable is what the joiner is told while the host is away.
func hostUnreachable(guildName string) error {
	if guildName == "" {
		guildName = "The guild"
	}
	return fmt.Errorf("app: %s's host is not reachable right now. Concord will finish joining as soon as it is: %w", guildName, errPinvHostUnreachable)
}

// The reasons a waiting invite can end refused, as the page words them.
const pinvReasonUsed = "used"

// pinvReasonOf names the host's refusal in err in one word.
func pinvReasonOf(err error) string {
	msg := err.Error()
	for refusal, reason := range map[string]string{
		pinvRefuseUsed:      pinvReasonUsed,
		pinvRefuseCancelled: "cancelled",
		pinvRefuseExpired:   "expired",
		pinvRefuseInvalid:   "invalid",
	} {
		if strings.Contains(msg, refusal) {
			return reason
		}
	}
	return "refused"
}

// PersonalInviteDismiss puts away an invite that is waiting for its host or
// was refused. Putting a waiting one away stops trying it and forgets its
// code. A consent, answered or not, is not put away here.
func (s *Service) PersonalInviteDismiss(guildID, iid string) error {
	j, ok := s.pinvJoinFor(guildID, iid)
	if !ok {
		return errors.New("app: no such invite")
	}
	if j.State != pinvJoinWaiting && j.State != pinvJoinFailed {
		return errors.New("app: that invite has been redeemed; answer it instead")
	}
	if err := s.store.DeletePInviteJoin(guildID, iid); err != nil {
		return err
	}
	s.emitGuildUpdate()
	return nil
}
