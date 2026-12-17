package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/panel"
)

// Channel panels on the wire and at rest (docs/CHANNEL-PANELS.md §6.1, §3.3).
//
// A panel is an ordinary message, its anchor. Its state is cells: signed
// single-writer registers carried in "panel_cell" actions on the channel's
// own topic. The frame's sender has no authority over what it carries; each
// cell stands on its own signature, checked against the key in its own name,
// and is folded by revision. The frame passes the gates every action passes
// in deliverMessageAs first (MLS, the sender's signature, membership, ban,
// channel access) and, before any of that is read, a per-leaf rate limit.

const panelCellKind = "panel_cell"

// panelFrame is the content of a panel_cell action.
type panelFrame struct {
	C []panel.Cell `json:"c"`
}

// panelFrameIsData reports whether a frame holds only data cells (§11): the
// volatile lane, which is not deposited in mailboxes. The sender never mixes
// the lanes in one frame (nextPanelFrame).
func panelFrameIsData(content string) bool {
	var f struct {
		C []struct {
			K string `json:"k"`
		} `json:"c"`
	}
	if json.Unmarshal([]byte(content), &f) != nil || len(f.C) == 0 {
		return false
	}
	for _, c := range f.C {
		if !panel.IsData(c.K) {
			return false
		}
	}
	return true
}

// Receive-side limit (§8): per sending leaf and channel, this many panel
// frames per window; the rest are dropped unread. The fold tolerates loss,
// so a dropped frame costs a sync, never a split.
//
// The table is one per guild, each bounded on its own and failing closed when
// full. Were it one table for the device, a guild with enough leaves and
// channels to fill it (its owner makes both) would shut out the senders of
// every other guild this device is in.
const (
	panelRecvFrames = 20
	panelRecvWindow = 10 * time.Second
	panelRecvKeys   = 4096 // bound on one guild's table
)

type panelRecvLimiter struct {
	mu   sync.Mutex
	seen map[string]map[string]panelWindow // guild -> leaf|channel -> window
}

type panelWindow struct {
	start time.Time
	n     int
}

// allow counts one frame from leaf in channel of guildID, and reports whether
// it is within the limit.
func (l *panelRecvLimiter) allow(guildID string, leaf []byte, channelID string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]map[string]panelWindow{}
	}
	seen := l.seen[guildID]
	if seen == nil {
		seen = map[string]panelWindow{}
		l.seen[guildID] = seen
	}
	k := string(leaf) + "|" + channelID
	w, ok := seen[k]
	if !ok || now.Sub(w.start) >= panelRecvWindow {
		if !ok && len(seen) >= panelRecvKeys {
			for key, old := range seen {
				if now.Sub(old.start) >= panelRecvWindow {
					delete(seen, key)
				}
			}
			if len(seen) >= panelRecvKeys {
				return false
			}
		}
		seen[k] = panelWindow{start: now, n: 1}
		return true
	}
	if w.n >= panelRecvFrames {
		return false
	}
	w.n++
	seen[k] = w
	return true
}

// panelDropped counts frames and cells refused, for tests and diagnostics.
type panelCounters struct {
	mu                                sync.Mutex
	limited, refused, stored, ignored int
}

func (c *panelCounters) add(limited, refused, stored, ignored int) {
	c.mu.Lock()
	c.limited += limited
	c.refused += refused
	c.stored += stored
	c.ignored += ignored
	c.mu.Unlock()
}

// panelAnchor returns the owner of the panel panelID in channelID: the
// anchor's sender, when this device holds the anchor live in that channel and
// it is an ordinary message ending in the marker (§2). A marked bot's anchor
// is a panel like anyone's: a bot is held to the roles it has (§7). Who may
// post the anchor at all is the live lane's send gate, as for any message.
func (s *Service) panelAnchor(_, channelID, panelID string) ([]byte, bool) {
	m, ok, err := s.store.MessageByID(panelID)
	if err != nil || !ok || m.ChannelID != channelID {
		return nil, false
	}
	if !isPanelAnchorRow(m) {
		return nil, false
	}
	return m.Sender, true
}

// isPanelAnchorRow: a live ordinary message whose body ends in the marker,
// by an account key, and proven: an unsigned row can arrive by sync from any
// member under anyone's name, and must not make a panel in that name.
func isPanelAnchorRow(m domain.Message) bool {
	return !m.Deleted && !m.Unverified && m.Kind == "" && len(m.Sender) == 32 && panel.IsAnchorContent(m.Content)
}

// panelConfig is the config this device holds for a panel: the owner's
// slot-0 cell, if it parses.
func (s *Service) panelConfig(panelID string, owner []byte) *panel.Config {
	c, ok, err := s.store.PanelCell(panelID, owner, panel.SlotConfig)
	if err != nil || !ok || c.Kind != panel.KindConfig {
		return nil
	}
	cfg, err := panel.ParseConfig(c.Body)
	if err != nil {
		return nil
	}
	return cfg
}

// panelMayRemove: the key holds Manage Messages in the guild now (§4). A
// marked bot is asked the same question as a person (§7).
func (s *Service) panelMayRemove(guildID string, key []byte) bool {
	return s.memberHasPerm(guildID, identity.FingerprintOf(key), PermManageMessages)
}

func (s *Service) panelIsMember(guildID string, key []byte) bool {
	return s.guildHasMember(guildID, identity.FingerprintOf(key))
}

func (s *Service) panelAdmitEnv(guildID, channelID string, owner []byte, cfg *panel.Config) panel.AdmitEnv {
	return panel.AdmitEnv{
		Guild: guildID, Chan: channelID, Owner: owner, Config: cfg,
		IsMember:  func(k []byte) bool { return s.panelIsMember(guildID, k) },
		MayRemove: func(k []byte) bool { return s.panelMayRemove(guildID, k) },
	}
}

var errPanelNoAnchor = errors.New("app: panel anchor not held")

// admitPanelCell runs admission (§3.3) and, if the cell passes, the fold. live
// adds the arrival-time gates the live lane applies to a cell signed by a
// member account: in the group, not muted, may post in the channel (§4). A
// banned author's cell is refused on every lane. It reports whether the cell
// was stored; errPanelNoAnchor when the anchor is not held.
func (s *Service) admitPanelCell(guildID, channelID string, c panel.Cell, live bool) (bool, error) {
	if c.Panel == "" {
		return false, nil
	}
	owner, ok := s.panelAnchor(guildID, channelID, c.Panel)
	if !ok {
		if _, held, err := s.store.MessageByID(c.Panel); err == nil && !held {
			return false, errPanelNoAnchor
		}
		return false, nil
	}
	cfg := s.panelConfig(c.Panel, owner)
	if err := panel.Admit(s.panelAdmitEnv(guildID, channelID, owner, cfg), c); err != nil && !s.ownPanelWrite(guildID, channelID, c, err) {
		return false, nil
	}
	fpr := identity.FingerprintOf(c.Author)
	if s.isBanned(guildID, fpr) {
		return false, nil
	}
	if live && s.guildHasMember(guildID, fpr) {
		if s.isMuted(guildID, fpr) || !s.canSendChannel(guildID, channelID, fpr) {
			return false, nil
		}
	}
	stored, err := s.store.PutPanelCell(c, panel.Tie(guildID, channelID, c), func(held panel.Cell) bool {
		return panel.Beats(guildID, channelID, c, held)
	})
	if err != nil || !stored {
		return false, err
	}
	if c.Slot == panel.SlotConfig {
		// A new config changes who has standing. What the authors it no
		// longer admits wrote goes now (prunePanel).
		s.prunePanel(guildID, channelID, c.Panel, owner)
	}
	s.notePanelChanged(channelID, c.Panel)
	return true, nil
}

// prunePanel drops the cells of a panel whose author has no standing under
// the config and the governance this device holds now: an author the config
// no longer lists, a slot past a quota that shrank, a member who left an open
// panel, a banned account, the removals of someone who no longer holds Manage
// Messages. Nothing shows such a cell and nothing serves it (panelServable),
// so keeping it buys nothing, and keeping all of them is unbounded: an owner
// can list thirty-two fresh keys, have them fill their slots, list thirty-two
// more, and so on, and every device would hold every round until the anchor
// went, and read all of it at each sync.
//
// It runs when a config is stored and before a sync is asked for. This
// account's own cells stay, its data cells (ownPanelWrite) and its removals:
// they are what sync brings back if the account is listed, or given Manage
// Messages, again. Anyone else's come back the same way, from their author,
// if their standing returns.
func (s *Service) prunePanel(guildID, channelID, panelID string, owner []byte) {
	regs, err := s.store.PanelTriples(panelID)
	if err != nil || len(regs) == 0 {
		return
	}
	env := s.panelAdmitEnv(guildID, channelID, owner, s.panelConfig(panelID, owner))
	self := s.PublicKey()
	banned := map[string]bool{}
	var gone []panel.Triple
	for _, r := range regs {
		if bytes.Equal(r.Author, self) {
			continue
		}
		b, asked := banned[string(r.Author)]
		if !asked {
			b = s.isBanned(guildID, identity.FingerprintOf(r.Author))
			banned[string(r.Author)] = b
		}
		if b || panel.Standing(env, panel.Cell{Panel: panelID, Author: r.Author, Slot: r.Slot}) != nil {
			gone = append(gone, r)
		}
	}
	if len(gone) == 0 {
		return
	}
	if err := s.store.DropPanelRegisters(panelID, gone); err == nil {
		s.panelStats.add(0, 0, 0, len(gone))
	}
}

// ownPanelWrite: this account's own cell in a data slot, refused only because
// the config this device holds does not admit it (yet). The author keeps it:
// it is the author's register, rendering shows it only once a config admits
// it, and sync serves it only to a peer that would admit it then. Without this
// a writer listed after writing, or whose listing is on the far side of a
// fork, would have nothing for sync to bring.
func (s *Service) ownPanelWrite(guildID, channelID string, c panel.Cell, err error) bool {
	if !errors.Is(err, panel.ErrNotAdmitted) && !errors.Is(err, panel.ErrSlot) {
		return false
	}
	if !bytes.Equal(c.Author, s.PublicKey()) || c.Slot < panel.FirstDataSlot || c.Slot >= panel.FirstDataSlot+panel.MaxSlotsOwner {
		return false
	}
	return panel.CheckEnvelope(c) == nil && panel.Verify(guildID, channelID, c)
}

// parsePanelFrame reads a frame's cells, bounded by the frame caps. Cells
// that name another panel than the frame's target are dropped.
func parsePanelFrame(m domain.Message) []panel.Cell {
	if len(m.Content) > panel.MaxFrameBytes || m.ReplyTo == "" {
		return nil
	}
	var f panelFrame
	if json.Unmarshal([]byte(m.Content), &f) != nil || len(f.C) > panel.MaxCellsFrame {
		return nil
	}
	out := f.C[:0]
	for _, c := range f.C {
		if c.Panel == m.ReplyTo {
			out = append(out, c)
		}
	}
	return out
}

// applyPanelFrame admits each cell of a live frame whose target is held.
// Nothing is recorded in applied_actions: the fold is idempotent, so there
// is nothing to replay (§3.2).
func (s *Service) applyPanelFrame(m domain.Message) error {
	s.mu.RLock()
	guildID := s.channelToGuild[m.ChannelID]
	s.mu.RUnlock()
	if guildID == "" {
		return nil
	}
	cells := parsePanelFrame(m)
	var firstErr error
	stored, refused := 0, 0
	for _, c := range cells {
		ok, err := s.admitPanelCell(guildID, m.ChannelID, c, true)
		switch {
		case err != nil && !errors.Is(err, errPanelNoAnchor):
			if firstErr == nil {
				firstErr = err
			}
		case ok:
			stored++
		default:
			refused++
		}
	}
	s.panelStats.add(0, refused, stored, 0)
	return firstErr
}

// Cells waiting for their anchor (§6.1). A frame that outruns its anchor is
// split into its cells, each checked against its own signature, and kept one
// per register, newest winning, for a short while. The anchor's arrival, by
// either lane, admits them again through the whole of admission.
const (
	panelHeldTTL       = heldActionTTL
	panelHeldCap       = 256
	panelHeldPerSender = 64
)

type panelHeldCell struct {
	guild, channel, fpr string
	c                   panel.Cell
	at                  time.Time
}

type panelHeld struct {
	mu    sync.Mutex
	cells map[panel.Key]panelHeldCell
}

func (s *Service) holdPanelFrame(guildID, fpr string, m domain.Message) {
	cells := parsePanelFrame(m)
	if len(cells) == 0 {
		return
	}
	now := time.Now()
	h := &s.panelHeld
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cells == nil {
		h.cells = map[panel.Key]panelHeldCell{}
	}
	for k, e := range h.cells {
		if now.Sub(e.at) >= panelHeldTTL {
			delete(h.cells, k)
		}
	}
	for _, c := range cells {
		// Data cells are not held at all (§6.1): sync brings them.
		if panel.IsData(c.Kind) || panel.CheckEnvelope(c) != nil || !panel.Verify(guildID, m.ChannelID, c) {
			continue
		}
		k := panel.KeyOf(c)
		if held, ok := h.cells[k]; ok {
			if panel.Beats(guildID, m.ChannelID, c, held.c) {
				h.cells[k] = panelHeldCell{guild: guildID, channel: m.ChannelID, fpr: fpr, c: c, at: now}
			}
			continue
		}
		n := 0
		for _, e := range h.cells {
			if e.fpr == fpr {
				n++
			}
		}
		if n >= panelHeldPerSender || len(h.cells) >= panelHeldCap {
			continue
		}
		h.cells[k] = panelHeldCell{guild: guildID, channel: m.ChannelID, fpr: fpr, c: c, at: now}
	}
}

// releasePanelHeld admits the cells waiting for anchor panelID.
func (s *Service) releasePanelHeld(panelID string) {
	h := &s.panelHeld
	h.mu.Lock()
	var due []panelHeldCell
	now := time.Now()
	for k, e := range h.cells {
		if k.Panel == panelID {
			delete(h.cells, k)
			if now.Sub(e.at) < panelHeldTTL {
				due = append(due, e)
			}
		}
	}
	h.mu.Unlock()
	for _, e := range due {
		_, _ = s.admitPanelCell(e.guild, e.channel, e.c, true)
	}
}

// OnPanel registers a callback fired when a panel's state changes here: at
// most once a second per panel, after the newest change (§8).
func (s *Service) OnPanel(fn func(channelID, panelID string)) {
	s.mu.Lock()
	s.onPanel = append(s.onPanel, fn)
	s.mu.Unlock()
}

const panelEventGap = time.Second

func (s *Service) notePanelChanged(channelID, panelID string) {
	s.panelEvMu.Lock()
	if s.panelEvDue == nil {
		s.panelEvDue = map[string]bool{}
	}
	key := channelID + "/" + panelID
	if s.panelEvDue[key] {
		s.panelEvMu.Unlock()
		return
	}
	s.panelEvDue[key] = true
	s.panelEvMu.Unlock()
	time.AfterFunc(panelEventGap, func() {
		s.panelEvMu.Lock()
		delete(s.panelEvDue, key)
		s.panelEvMu.Unlock()
		s.mu.RLock()
		cbs := append([]func(string, string){}, s.onPanel...)
		s.mu.RUnlock()
		for _, cb := range cbs {
			cb(channelID, panelID)
		}
	})
}

// sendPanelCells publishes cells in one panel_cell frame on the anchor's
// channel. Each must already be signed; this device applies the frame to its
// own copy as any action is.
func (s *Service) sendPanelCells(channelID, panelID string, cells []panel.Cell) error {
	if len(cells) == 0 || len(cells) > panel.MaxCellsFrame {
		return fmt.Errorf("app: a panel frame holds 1 to %d cells", panel.MaxCellsFrame)
	}
	raw, err := json.Marshal(panelFrame{C: cells})
	if err != nil {
		return err
	}
	if len(raw) > panel.MaxFrameBytes {
		return fmt.Errorf("app: panel frame over %d bytes", panel.MaxFrameBytes)
	}
	_, err = s.sendCore(channelID, string(raw), panelCellKind, panelID, "", "", nil, false, "")
	return err
}

// signPanelCell fills in this account's key, the next revision of its
// register, the time, and the signature.
func (s *Service) signPanelCell(guildID, channelID string, c panel.Cell) (panel.Cell, error) {
	c.Author = s.PublicKey()
	held, ok, err := s.store.PanelCell(c.Panel, c.Author, c.Slot)
	if err != nil {
		return panel.Cell{}, err
	}
	c.Rev = 1
	if ok {
		if held.Rev == ^uint64(0) {
			return panel.Cell{}, errPanelMaxRev
		}
		c.Rev = held.Rev + 1
	}
	c.At = time.Now().UnixMilli()
	// A data cell's revision is at least the time in milliseconds, as a
	// feed's is (§12.2). Data cells reach disk at most every 30 s, so after
	// an unclean exit this device may hold an older revision than its peers
	// do; counting on from it, its pushes would lose the fold until they
	// passed the lost ones. The clock is past them.
	if panel.IsData(c.Kind) {
		if ms := c.At; ms > 0 && uint64(ms) > c.Rev {
			c.Rev = uint64(ms)
		}
	}
	c.Sig = s.id.Sign(panel.SigningBytes(guildID, channelID, c))
	return c, nil
}

// writePanelCell writes one of this account's own registers.
func (s *Service) writePanelCell(channelID, panelID string, slot uint16, kind string, body []byte) (panel.Cell, error) {
	s.mu.RLock()
	guildID, ok := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !ok {
		return panel.Cell{}, fmt.Errorf("app: unknown channel %s", channelID)
	}
	c, err := s.signPanelCell(guildID, channelID, panel.Cell{Panel: panelID, Slot: slot, Kind: kind, Body: body})
	if err != nil {
		return panel.Cell{}, err
	}
	if err := s.sendPanelCells(channelID, panelID, []panel.Cell{c}); err != nil {
		return panel.Cell{}, err
	}
	return c, nil
}

// errBotPanelSkew is the honest bot's refusal while builds that refuse it are
// still peers (§7, §10).
var errBotPanelSkew = errors.New("app: a bot does not yet pin, unpin or delete a panel another account made: " +
	"Concord 0.69.16 and older refuse it, and a pin is a toggle, so the guild would disagree about the channel")

// botPanelSkewRefusal is checked by this device before it sends a pin, unpin
// or delete (§7, §10). Receivers on this build judge a marked bot's pin and
// delete by its roles alone, like a person's. Receivers on 0.69.16 and older
// refuse them when the target is a panel anchor whose author is not a marked
// bot. A pin is a toggle, so a pin that some devices apply and others refuse
// leaves the guild disagreeing about the pinned state until the next toggle
// inverts it, and a delete that some devices refuse leaves a panel standing
// on them. So an honest marked bot does not send either while those builds
// may still be peers. Its own panel is not held back: old builds see a bot's
// anchor as an ordinary message, which its author may pin and delete there
// too. Lifting this later is a change to senders only.
//
// The row is judged in the guild its own channel belongs to, not the one the
// caller names, so naming another channel does not step around it.
func (s *Service) botPanelSkewRefusal(targetID string) error {
	m, ok, err := s.store.MessageByID(targetID)
	if err != nil || !ok || !isPanelAnchorRow(m) {
		return nil
	}
	s.mu.RLock()
	guildID := s.channelToGuild[m.ChannelID]
	s.mu.RUnlock()
	if guildID == "" || !s.IsMarkedBot(guildID, s.id.Fingerprint()) {
		return nil
	}
	if s.IsMarkedBot(guildID, accountFingerprintOf(m.Sender)) {
		return nil
	}
	return errBotPanelSkew
}

// PanelView is what panel panelID in channelID shows on this device (§4): a
// pure function of the anchor, the cells held and the guild's governance as
// folded now. ok is false when the row is not a panel here.
func (s *Service) PanelView(channelID, panelID string) (panel.View, bool, error) {
	s.mu.RLock()
	guildID, known := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !known {
		return panel.View{}, false, fmt.Errorf("app: unknown channel %s", channelID)
	}
	owner, ok := s.panelAnchor(guildID, channelID, panelID)
	if !ok {
		return panel.View{}, false, nil
	}
	// A panel stands while its owner does: a member of the guild now, and not
	// banned. Otherwise the anchor is drawn as the text it is, and its config
	// no longer governs anything on screen.
	if ofpr := identity.FingerprintOf(owner); !s.guildHasMember(guildID, ofpr) || s.isBanned(guildID, ofpr) {
		return panel.View{}, false, nil
	}
	cells, err := s.store.PanelCells(panelID, nil, 0, 0)
	if err != nil {
		return panel.View{}, false, err
	}
	return panel.Render(panelID, panel.ViewEnv{
		Owner:      owner,
		FeedsBound: s.memberHasPerm(guildID, identity.FingerprintOf(owner), PermManageChannels),
		IsMember:   func(k []byte) bool { return s.panelIsMember(guildID, k) },
		IsBanned:   func(k []byte) bool { return s.isBanned(guildID, identity.FingerprintOf(k)) },
		MayRemove:  func(k []byte) bool { return s.panelMayRemove(guildID, k) },
	}, cells), true, nil
}
