package app

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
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

// pinvRetryFirst and pinvRetryMax bound the wait between attempts. A test
// changes the first while every running service's retry loop reads it, so it
// is atomic (pinvRetryFirstWait reads it, setPinvRetryFirst sets it).
var (
	pinvRetryFirst atomic.Int64 // a time.Duration
	pinvRetryMax   = 5 * time.Minute
)

func init() { pinvRetryFirst.Store(int64(20 * time.Second)) }

func pinvRetryFirstWait() time.Duration { return time.Duration(pinvRetryFirst.Load()) }

// setPinvRetryFirst sets the first wait and returns the one it replaced.
func setPinvRetryFirst(d time.Duration) time.Duration {
	return time.Duration(pinvRetryFirst.Swap(int64(d)))
}

// holdForHost keeps a code whose host did not answer, to be tried again. It
// is called only for the person's own press. An invite this account has
// already redeemed keeps its record. A code already past its end is not
// kept, and the reason is returned.
func (s *Service) holdForHost(code string, pc personalCode, iid string) (ended string) {
	ic := pc.Invite
	s.pinvJoinMu.Lock()
	defer s.pinvJoinMu.Unlock()
	// Already waiting: the loop's backoff stands. Already redeemed: that
	// record stands.
	if prev, ok := s.pinvJoinFor(ic.GuildID, iid); ok && prev.State != pinvJoinFailed {
		return ""
	}
	j := pinvJoin{
		Guild: ic.GuildID, GuildName: ic.GuildName, IID: iid, Host: ic.OwnerID, HostAddrs: ic.OwnerAddr,
		Bootstrap: ic.Bootstrap, State: pinvJoinWaiting, Code: code, At: time.Now().Unix(), Expires: pc.Expires,
	}
	if r := pinvWaitEnded(j, time.Now()); r != "" {
		return r
	}
	if s.savePinvJoin(j) != nil {
		return ""
	}
	s.kickPinvRetry()
	s.emitGuildUpdate()
	return ""
}

// pinvMaxWait is how long an invite without an expiry of its own waits for
// its host. Every attempt dials the addresses the code names, so a wait
// without end would tell whoever wrote the link when this person is online,
// and from where, for as long as Concord is installed.
const pinvMaxWait = 14 * 24 * time.Hour

// pinvWaitEnded is the reason a waiting invite's wait is over at now, or "".
func pinvWaitEnded(j pinvJoin, now time.Time) string {
	if j.Expires > 0 {
		if now.Unix() >= j.Expires {
			return pinvReasonExpired
		}
		return ""
	}
	if now.Sub(time.Unix(j.At, 0)) >= pinvMaxWait {
		return pinvReasonUnreachable
	}
	return ""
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
	wait := pinvRetryFirstWait()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.bgWakeCh():
			wait = pinvRetryFirstWait()
		case <-s.pinvRetryKick:
			wait = pinvRetryFirstWait()
			// The attempt that just failed is the one that queued this;
			// the next is a wait away.
			continue
		case <-time.After(s.bgPace(wait)):
		}
		if s.retryWaitingInvites() {
			wait = min(2*wait, pinvRetryMax)
		} else {
			wait = pinvRetryFirstWait()
		}
	}
}

// retryWaitingInvites tries each waiting invite once, and reports whether
// any is still waiting. An attempt writes nothing for a record the person
// has put away in the meantime.
func (s *Service) retryWaitingInvites() (waiting bool) {
	for _, j := range s.pinvJoins() {
		if j.State != pinvJoinWaiting || j.Code == "" {
			continue
		}
		if r := pinvWaitEnded(j, time.Now()); r != "" {
			s.endWait(j, r)
			continue
		}
		_, err := s.joinPersonal(j.Code, true)
		var pe *PersonalInviteError
		switch {
		case err == nil, errors.Is(err, errPinvPutAway):
		case errors.As(err, &pe) && pe.Reason == pinvReasonWaiting:
			waiting = true
		default:
			// Refused: used, cancelled, expired, invalid. The code is
			// worth nothing now and is not kept.
			s.endWait(j, pinvReasonOf(err))
		}
	}
	return waiting
}

// endWait marks a waiting invite failed with reason and forgets its code,
// unless the person has put it away or it has moved on meanwhile.
func (s *Service) endWait(j pinvJoin, reason string) {
	s.pinvJoinMu.Lock()
	defer s.pinvJoinMu.Unlock()
	cur, ok := s.pinvJoinFor(j.Guild, j.IID)
	if !ok || cur.State != pinvJoinWaiting {
		return
	}
	cur.State, cur.Code, cur.Reason = pinvJoinFailed, "", reason
	_ = s.savePinvJoin(cur)
	s.emitGuildUpdate()
}

// hostUnreachable is what the joiner is told while the host is away.
func hostUnreachable(guildName string) error {
	if guildName == "" {
		guildName = "The guild"
	}
	return fmt.Errorf("app: %s's host is not reachable right now. Concord will finish joining as soon as it is: %w", guildName, errPinvHostUnreachable)
}

// The reasons a personal invite can be refused or end, as the page words
// them: the host's refusals, the wait, and the wait ending with no answer.
const (
	pinvReasonUsed        = "used"
	pinvReasonExpired     = "expired"
	pinvReasonWaiting     = "waiting"
	pinvReasonUnreachable = "unreachable"
	pinvReasonRefused     = "refused"
)

// PersonalInviteError is a personal invite's refusal, or its wait for an
// absent host, with the reason as a field (used, expired, cancelled,
// invalid, waiting) for the page to branch on.
type PersonalInviteError struct {
	Reason string
	err    error
}

func (e *PersonalInviteError) Error() string {
	if e.err == nil {
		return "app: personal invite: " + e.Reason
	}
	return e.err.Error()
}
func (e *PersonalInviteError) Unwrap() error { return e.err }

// errPinvPutAway ends a retry attempt whose invite was put away while it
// was under way.
var errPinvPutAway = errors.New("app: that invite was put away")

// pinvRetryAttemptHook runs in a retry attempt between the round trip and
// anything it writes, with the round trip's error; tests use it to put an
// invite away mid-attempt.
var pinvRetryAttemptHook atomic.Pointer[func(err error)] // atomic: every service's retry reads it

// pinvReasonOf names the host's refusal in err in one word.
func pinvReasonOf(err error) string {
	msg := err.Error()
	for refusal, reason := range map[string]string{
		pinvRefuseUsed:      pinvReasonUsed,
		pinvRefuseCancelled: "cancelled",
		pinvRefuseExpired:   pinvReasonExpired,
		pinvRefuseInvalid:   "invalid",
	} {
		if strings.Contains(msg, refusal) {
			return reason
		}
	}
	return pinvReasonRefused
}

// PersonalInviteDismiss puts away an invite that is waiting for its host or
// was refused. Putting a waiting one away stops trying it and forgets its
// code. A consent, answered or not, is not put away here.
func (s *Service) PersonalInviteDismiss(guildID, iid string) error {
	s.pinvJoinMu.Lock()
	defer s.pinvJoinMu.Unlock()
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
