package app

import (
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// Background mode (phones). Measured on Android with the app backgrounded and
// the screen off, the core kept up the exact same cadence as foregrounded:
// ~4 packets/second combined (DHT discovery every 15s, guild reconcile every
// 20s, mailbox sweep every 60s, own-device dials every 30s, plus gossip
// heartbeats), ~45 KB/min through the radio. The CPU cost is nothing — the
// battery cost is the radio: a packet every few hundred milliseconds means the
// Wi-Fi chip never enters power-save and a cellular modem never leaves the
// high-power RRC state, which reads as "Concord eats the battery" even though
// the app is doing almost no work.
//
// So the shells tell the core when the app leaves the screen, and every
// periodic loop stretches to one slow shared beat. What stays untouched, on
// purpose, is everything that makes a backgrounded phone reachable: the open
// connections (rendezvous, relay reservation, gossip mesh) are kept, gossipsub
// keeps delivering messages instantly, and the foreground-return path (Nudge +
// the loops waking on bgWake) catches up the moment the user comes back.
const backgroundBeat = 3 * time.Minute

// SetBackground switches the periodic loops between their foreground cadence
// and the slow background beat. Idempotent; safe from any goroutine. On the
// background→foreground edge every throttled loop is woken immediately, so
// returning to the app never waits out a beat that was scheduled while asleep.
func (s *Service) SetBackground(bg bool) {
	s.bgMu.Lock()
	changed := s.bg != bg
	s.bg = bg
	var wake chan struct{}
	if changed && !bg && s.bgWake != nil {
		wake = s.bgWake
		s.bgWake = nil
	}
	s.bgMu.Unlock()
	if !changed {
		return
	}
	// One line per real transition, because "why is this node quiet" and "why is
	// this node still chattering" are both questions that have been asked of a
	// log with nothing in it to answer them. Only on a change: the shells report
	// visibility on every tab switch.
	if bg {
		log.Printf("concord/app: nobody is looking, periodic loops slow to %s", backgroundBeat)
	} else {
		log.Printf("concord/app: back on screen, periodic loops resume their eager cadence")
	}
	s.host.SetBackground(bg)
	// Typing topics are meshed only while somebody is looking at a screen; see
	// typing.go. This is the one thing background mode drops outright rather
	// than slowing down, and it is safe to drop precisely because the feature
	// has no meaning in this state.
	s.syncTypingTopics()
	if wake != nil {
		close(wake) // foreground again: run the throttled loops now
	}
	if !bg {
		s.kickMailTalk() // a phone stopped reading a mailbox in use meanwhile
	}
}

func (s *Service) backgrounded() bool {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	return s.bg
}

// SetMetered passes the OS's "these bytes are billed" answer down to the host,
// where it holds the DHT loops to a gentler floor even with the app on screen
// (see meteredFloor in internal/net/dht.go).
//
// Deliberately not plumbed into bgPace. The loops paced here are the ones that
// carry correctness — the heal/anti-entropy tick, the mailbox sweep, the
// scheduled-send queue, reaching this account's own other devices — and a data
// plan is not a reason to deliver a message late or let two peers stay diverged.
// What metered buys is the search for peers we do not have, which is where the
// packets actually are: a Kademlia walk is many small datagrams to many hosts,
// the worst possible shape for a cellular radio trying to sleep.
func (s *Service) SetMetered(m bool) {
	s.host.SetMetered(m)
}

// bgPace stretches a foreground interval to the background beat while the app
// is backgrounded. Intervals already slower than the beat are left alone.
func (s *Service) bgPace(fg time.Duration) time.Duration {
	if s.backgrounded() && fg < backgroundBeat {
		return backgroundBeat
	}
	return fg
}

// bgWakeCh returns a channel closed on the next background→foreground switch,
// so paced loops can park on it alongside their timer.
func (s *Service) bgWakeCh() <-chan struct{} {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	if s.bgWake == nil {
		s.bgWake = make(chan struct{})
	}
	return s.bgWake
}

// ---- scheduled sends ----
// Send-later used to live in the frontend: localStorage plus a JS ticker, which
// meant closing the window silently killed every queued message. The queue now
// lives in the store and this loop fires it, so a scheduled send only needs
// this device's Concord running — in the tray, backgrounded, window closed —
// when the time comes.

// scheduledSendTick paces the sweep. Coarse on purpose, like the event
// announcer: "send at 9:00" landing at 9:00:29 is invisible, and bgPace
// stretches it to the background beat on a backgrounded phone (a queued
// message then lands within one beat of its time, still better than never).
const scheduledSendTick = 30 * time.Second

// ScheduleSend queues a message to be sent later on this device. fireAt is
// unix seconds; a past time fires on the next sweep. Returns the queue row id.
func (s *Service) ScheduleSend(channelID, content, replyTo string, fireAt int64) (string, error) {
	s.mu.RLock()
	_, ok := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("app: unknown channel %s", channelID)
	}
	if content == "" {
		return "", fmt.Errorf("app: empty scheduled message")
	}
	ss := store.ScheduledSend{
		ID:        domain.NewID(),
		ChannelID: channelID,
		Content:   content,
		ReplyTo:   replyTo,
		FireAt:    fireAt,
		Created:   time.Now().Unix(),
	}
	if err := s.store.AddScheduledSend(ss); err != nil {
		return "", err
	}
	return ss.ID, nil
}

// CancelScheduledSend removes a queued send before it fires.
func (s *Service) CancelScheduledSend(id string) error {
	return s.store.DeleteScheduledSend(id)
}

// ScheduledSends returns the queue, soonest first, for the manager UI.
func (s *Service) ScheduledSends() ([]store.ScheduledSend, error) {
	return s.store.ScheduledSends()
}

// runScheduledSendLoop sweeps the send-later queue. Started once at service
// start; lives until shutdown.
//
// It is the one loop that does not simply take the background beat. Everything
// else these loops do is speculative — a DHT walk, a reconcile, a dial — work
// worth deferring when nobody is looking. A queued send is the opposite: a
// wall-clock promise the user made to somebody else, and the case the manager
// brags about ("even if this window closes") is exactly the case where nobody
// is looking, so the beat that fires it had stretched to three minutes. Timed:
// a send queued for 70 seconds' time, with the browser then closed, landed 131
// seconds late.
//
// So when something is genuinely due sooner than the paced beat, the loop waits
// for THAT instead. Only for a deadline still in the future: a row that is
// already overdue and failing to send keeps the paced retry cadence rather than
// spinning on it, and an empty queue — the ordinary state — costs nothing at
// all and sleeps the full beat.
func (s *Service) runScheduledSendLoop() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.bgWakeCh():
			// Foregrounded: fire anything that came due during the slow beat.
		case <-time.After(s.nextScheduledWait(time.Now())):
		}
		s.fireDueScheduledSends(time.Now().Unix())
	}
}

// nextScheduledWait is how long to sleep before the next sweep: the paced beat,
// or the next queued send's own deadline when that comes first.
func (s *Service) nextScheduledWait(now time.Time) time.Duration {
	paced := s.bgPace(scheduledSendTick)
	q, err := s.store.ScheduledSends()
	if err != nil || len(q) == 0 {
		return paced
	}
	return scheduledWait(now, paced, q[0].FireAt) // sorted soonest-first
}

// scheduledWait is the arithmetic on its own, so the boundary can be tested
// without waiting out a beat.
func scheduledWait(now time.Time, paced time.Duration, fireAt int64) time.Duration {
	d := time.Unix(fireAt, 0).Sub(now)
	if d <= 0 || d >= paced {
		return paced
	}
	// A second past the deadline rather than exactly on it: firing at fireAt-ε
	// finds nothing due and sleeps another whole beat.
	return d + time.Second
}

// fireDueScheduledSends sends every queued message whose time has come through
// the normal SendMessage path, deleting each row only after its send succeeds —
// a transient failure (guild still healing, no peers yet) keeps the row and
// retries next sweep. A row whose channel no longer exists is dropped: it can
// never send, and retrying it forever would just be a log leak.
// Split from the loop so tests can drive the time boundary directly.
func (s *Service) fireDueScheduledSends(now int64) {
	due, err := s.store.DueScheduledSends(now)
	if err != nil {
		log.Printf("concord/app: scheduled sends: %v", err)
		return
	}
	for _, ss := range due {
		s.mu.RLock()
		_, known := s.channelToGuild[ss.ChannelID]
		s.mu.RUnlock()
		if !known {
			log.Printf("concord/app: dropping scheduled send %s — its channel is gone", ss.ID)
			_ = s.store.DeleteScheduledSend(ss.ID)
			continue
		}
		if _, err := s.sendScheduled(ss.ChannelID, ss.Content, ss.ReplyTo); err != nil {
			if errors.Is(err, ErrDashboardPost) {
				// The channel became a dashboard: no retry will send it.
				log.Printf("concord/app: dropping scheduled send %s — its channel takes panels only", ss.ID)
				_ = s.store.DeleteScheduledSend(ss.ID)
				continue
			}
			log.Printf("concord/app: scheduled send %s failed (will retry): %v", ss.ID, err)
			continue
		}
		_ = s.store.DeleteScheduledSend(ss.ID)
	}
}
