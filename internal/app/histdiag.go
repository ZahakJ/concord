package app

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"strconv"
	"sync"
	"time"
)

// histdiag.go: what this device can say about history that did not arrive.
//
// A member's archive, mirror policy and catch-up used to fail without a word:
// an answer too large to send was dropped, a manifest from a key the device
// could not tie to the owner was skipped, a page nobody served came back as
// an empty screen. The member saw empty channels and the core log said
// nothing (28 Dec). Each of those now counts here, keeps its reason, logs a
// line (at most one a minute per kind, so one noisy kind cannot hide
// another), and is readable in Settings → Connection → Stats & diagnostics
// through HistoryDiagnostics. Guild ids and reasons only: no message, name
// or address.

const (
	// maxSyncFrame is the transport's frame (internal/net maxInviteFrame):
	// one catch-up answer may not be larger.
	maxSyncFrame = 1 << 20
	// syncCipherOverhead bounds what MLS adds to a payload it encrypts.
	syncCipherOverhead = 4096
	// syncFrameSlack is room for the answer's own JSON around the payload.
	syncFrameSlack = 16 << 10
	// maxSyncShrinks is how many times one answer is rebuilt at half the
	// budget before it is sent without a payload.
	maxSyncShrinks = 4
	// maxHistEvents is how many recent events the diagnostics keep.
	maxHistEvents = 48
)

// HistEvent is one thing that went wrong, as the diagnostics list it.
type HistEvent struct {
	At     int64  `json:"at"` // unix seconds
	Kind   string `json:"kind"`
	Guild  string `json:"guild,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// HistDiagnostics is the HistoryDiagnostics answer.
type HistDiagnostics struct {
	Counts map[string]int64 `json:"counts"`
	Recent []HistEvent      `json:"recent"`
	// Guilds is, for each guild this device is in, what it holds of the
	// guild's history records: whether an archive index and a mirror policy
	// are held, whether history is still pending here, and when a catch-up
	// last finished (0: never since launch).
	Guilds []HistGuildState `json:"guilds"`
}

// HistGuildState is one guild's line in the diagnostics.
type HistGuildState struct {
	Guild       string `json:"guild"`
	Archive     bool   `json:"archive"`
	Policy      bool   `json:"policy"`
	Pending     bool   `json:"pending"`
	LastCatchUp int64  `json:"lastCatchUp,omitempty"`
	HeldStatus  bool   `json:"heldStatus,omitempty"`
}

// The kinds, one line each in the diagnostics.
const (
	histSyncFailed      = "catch-up failed"
	histSyncShrunk      = "catch-up answer shrunk to fit"
	histSyncTooLarge    = "catch-up answer too large to send"
	histArchiveRefused  = "archive index refused"
	histArchivePage     = "archive page unavailable"
	histPolicyRefused   = "mirror policy refused"
	histStatusRefused   = "bridge status refused"
	histStatusHeld      = "bridge status held for its policy"
	histStatusReapplied = "held bridge status accepted"
)

type histDiag struct {
	mu     sync.Mutex
	counts map[string]int64
	recent []HistEvent
	logged map[string]time.Time
	caught map[string]int64 // guild -> unix seconds of the last finished catch-up
}

var histDiagState = &histDiag{}

func (d *histDiag) note(kind, guildID, reason string) {
	now := time.Now()
	d.mu.Lock()
	if d.counts == nil {
		d.counts, d.logged = map[string]int64{}, map[string]time.Time{}
	}
	d.counts[kind]++
	n := d.counts[kind]
	d.recent = append(d.recent, HistEvent{At: now.Unix(), Kind: kind, Guild: guildID, Reason: reason})
	if len(d.recent) > maxHistEvents {
		d.recent = d.recent[len(d.recent)-maxHistEvents:]
	}
	quiet := now.Sub(d.logged[kind]) < refusalLogInterval
	if !quiet {
		d.logged[kind] = now
	}
	d.mu.Unlock()
	if !quiet {
		log.Printf("concord/app: history: %s in guild %s: %s (%d this session)", kind, guildID, reason, n)
	}
}

func (d *histDiag) caughtUp(guildID string) {
	d.mu.Lock()
	if d.caught == nil {
		d.caught = map[string]int64{}
	}
	d.caught[guildID] = time.Now().Unix()
	d.mu.Unlock()
}

func (d *histDiag) count(kind string) int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.counts[kind]
}

func noteSyncShrunk(guildID string, size, budget int) {
	histDiagState.note(histSyncShrunk, guildID, "an answer of "+kib(size)+" was rebuilt with a budget of "+kib(budget/2))
}

func noteSyncTooLarge(guildID string, size int) {
	histDiagState.note(histSyncTooLarge, guildID, "an answer of "+kib(size)+" went without its payload")
}

// syncFailureReason maps a catch-up's transport error to a closed list: a raw
// libp2p error names peers and their addresses, which the diagnostics, the
// log and Copy diagnostics must not carry.
func syncFailureReason(err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "deadline") || strings.Contains(msg, "timeout"):
		return "timed out"
	case strings.Contains(msg, "open sync stream"):
		return "could not reach the member"
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(msg, "reset") || strings.Contains(msg, "closed"):
		return "the answer was cut off or never sent"
	case strings.Contains(msg, "frame too large"):
		return "the answer was too large"
	default:
		return "another transport error"
	}
}

func kib(n int) string {
	return strconv.Itoa(n/1024) + " KiB"
}

// HistoryDiagnostics reports what this device knows about history that did
// not arrive, and what it holds of each guild's history records.
func (s *Service) HistoryDiagnostics() HistDiagnostics {
	d := histDiagState
	d.mu.Lock()
	out := HistDiagnostics{Counts: map[string]int64{}, Recent: append([]HistEvent(nil), d.recent...)}
	for k, v := range d.counts {
		out.Counts[k] = v
	}
	caught := make(map[string]int64, len(d.caught))
	for k, v := range d.caught {
		caught[k] = v
	}
	d.mu.Unlock()
	s.mu.RLock()
	var ids []string
	for id, g := range s.guilds {
		if g.Kind == "" {
			ids = append(ids, id)
		}
	}
	s.mu.RUnlock()
	for _, id := range ids {
		_, _, hasArchive := s.guildChronicle(id)
		hasPolicy := false
		for net := range bridgeNets {
			if s.bridgePolicy(id, net) != nil {
				hasPolicy = true
			}
		}
		out.Guilds = append(out.Guilds, HistGuildState{
			Guild: id, Archive: hasArchive, Policy: hasPolicy, Pending: s.HistoryPending(id),
			LastCatchUp: caught[id], HeldStatus: s.heldStatuses.has(id),
		})
	}
	return out
}
