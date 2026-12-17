package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/panel"
)

// The calls a person and a bot make on panels (docs/CHANNEL-PANELS.md §7).
//
// Every write is checked here first against what receivers will check, so
// this device never reports success for a write nobody keeps: the send right,
// the mute, and the writer's standing under the config held. It is then
// applied here at once and queued for the wire, where writes to one channel
// leave in frames of up to sixteen cells under a per-channel sender limit
// that fits inside every receiver's (§8).
//
// The page never sends a revision back. Revisions are uint64 and an author
// may set one anywhere; JavaScript rounds past 2^53. A removal names a
// register by (author, slot) and reads the revision from the store.

// Sender limits. A receiver takes 20 frames per 10 seconds per leaf and
// channel, across every panel, in windows that open at the first frame it
// sees; the sender stays under it. The sender's window is a second longer
// than the receiver's and each frame is stamped once it has left, so two
// bursts that arrive closer together than they were sent (a slow first
// publish, jitter on the mesh) still fit in one receiver window.
const (
	panelSendFrames = 18
	panelSendWindow = 11 * time.Second
	// panelQueueMax bounds the cells waiting to leave in one channel. Past it
	// a write is refused with an error, not sent.
	panelQueueMax = 512
)

var (
	errPanelNotPanel  = errors.New("app: that message is not a panel")
	errPanelNotOwner  = errors.New("app: only the panel's owner can change its settings")
	errPanelNoWrite   = errors.New("app: you are not listed as a writer on this panel")
	errPanelNoRemove  = errors.New("app: removing someone else's item needs the panel's owner or the Manage messages permission")
	errPanelBusy      = errors.New("app: too many panel changes waiting to send in this channel; try again shortly")
	errPanelFull      = errors.New("app: all of your slots on this panel are in use")
	errPanelBadItem   = errors.New("app: an item needs a title of 1 to 120 characters, and must fit in 1 KiB")
	errPanelMaxRev    = errors.New("app: this register is at its last revision")
	errPanelNoSuchRow = errors.New("app: no such item")
	errPanelBadData   = errors.New("app: that data does not fit its kind: see docs/CHANNEL-PANELS.md §11 for num, gauge, series and table, each within 4 KiB")
)

// panelOut is the queue of own cells waiting to leave, per channel.
type panelOut struct {
	// write is held across one whole own write: the choice of a slot or the
	// reading of a list, the signing at the next revision, the store and the
	// queueing. Without it two calls at once pick the same free slot or the
	// same revision, and one caller is told it wrote what the other replaced.
	write  sync.Mutex
	mu     sync.Mutex
	queues map[string]*panelQueue
}

type panelQueue struct {
	cells   []panel.Cell // newest write per register, oldest first
	sent    []time.Time  // frame send times within the window
	running bool
}

// enqueuePanelCell queues an own cell for its channel. A queued write to the
// same register is replaced: only the newest needs to leave.
func (s *Service) enqueuePanelCell(channelID string, c panel.Cell) error {
	s.panelOut.mu.Lock()
	defer s.panelOut.mu.Unlock()
	if s.panelOut.queues == nil {
		s.panelOut.queues = map[string]*panelQueue{}
	}
	q := s.panelOut.queues[channelID]
	if q == nil {
		q = &panelQueue{}
		s.panelOut.queues[channelID] = q
	}
	k := panel.KeyOf(c)
	for i, x := range q.cells {
		if panel.KeyOf(x) == k {
			// Only a newer write replaces one waiting: a floor release
			// that raced a fresher push must not send the older value.
			if c.Rev > x.Rev {
				q.cells[i] = c
			}
			return nil
		}
	}
	if len(q.cells) >= panelQueueMax {
		return errPanelBusy
	}
	q.cells = append(q.cells, c)
	if !q.running {
		q.running = true
		go s.drainPanelQueue(channelID, q)
	}
	return nil
}

// panelQueueRoom reports whether a write to register k can be queued in the
// channel: it replaces a queued write, or the queue is not full. writeOwnCell
// asks before it stores, so a write that cannot leave is not kept here either.
func (s *Service) panelQueueRoom(channelID string, k panel.Key) bool {
	s.panelOut.mu.Lock()
	defer s.panelOut.mu.Unlock()
	q := s.panelOut.queues[channelID]
	if q == nil || len(q.cells) < panelQueueMax {
		return true
	}
	for _, x := range q.cells {
		if panel.KeyOf(x) == k {
			return true
		}
	}
	return false
}

// panelFrameOverhead is the frame around its cells: {"c":[ ]}.
const panelFrameOverhead = len(`{"c":[]}`)

// nextPanelFrame takes from the head of a queue the cells of one frame: those
// of the first cell's panel and lane, in order, at most panel.MaxCellsFrame of them and
// at most panel.MaxFrameBytes once marshalled, the cap every receiver drops a
// frame over. Sixteen items of a few hundred bytes each are past that cap, so
// the count alone does not bound a frame. The first cell always goes: one cell
// within its envelope is well under the cap.
func nextPanelFrame(cells []panel.Cell) (frame, rest []panel.Cell) {
	if len(cells) == 0 {
		return nil, nil
	}
	pid := cells[0].Panel
	data := panel.IsData(cells[0].Kind)
	size := panelFrameOverhead
	full := false
	for _, c := range cells {
		// One lane a frame: data cells are not deposited in mailboxes (§11),
		// and a frame is deposited whole or not at all.
		if c.Panel != pid || panel.IsData(c.Kind) != data || full || len(frame) >= panel.MaxCellsFrame {
			rest = append(rest, c)
			continue
		}
		raw, _ := json.Marshal(c)
		if len(frame) > 0 && size+len(raw)+1 > panel.MaxFrameBytes {
			// Stop here rather than skip ahead: cells leave in the order
			// they were written.
			full = true
			rest = append(rest, c)
			continue
		}
		size += len(raw) + 1
		frame = append(frame, c)
	}
	return frame, rest
}

// drainPanelQueue sends a channel's queued cells, a frame per panel of up to
// sixteen within the frame's byte cap, no faster than the sender limit.
func (s *Service) drainPanelQueue(channelID string, q *panelQueue) {
	for {
		s.panelOut.mu.Lock()
		if len(q.cells) == 0 {
			q.running = false
			s.panelOut.mu.Unlock()
			return
		}
		now := time.Now()
		keep := q.sent[:0]
		for _, t := range q.sent {
			if now.Sub(t) < panelSendWindow {
				keep = append(keep, t)
			}
		}
		q.sent = keep
		if len(q.sent) >= panelSendFrames {
			wait := panelSendWindow - now.Sub(q.sent[0])
			s.panelOut.mu.Unlock()
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(wait):
			}
			continue
		}
		frame, rest := nextPanelFrame(q.cells)
		pid := frame[0].Panel
		q.cells = rest
		s.panelOut.mu.Unlock()
		if err := s.sendPanelCells(channelID, pid, frame); err != nil {
			logPanelSend(channelID, pid, err)
		}
		// Stamped once it has left: the receiver counts arrivals.
		s.panelOut.mu.Lock()
		q.sent = append(q.sent, time.Now())
		s.panelOut.mu.Unlock()
	}
}

func logPanelSend(channelID, panelID string, err error) {
	log.Printf("concord/app: panels: a frame for %s in %s was not sent: %v", panelID, channelID, err)
}

// panelGuildOf resolves a channel's guild.
func (s *Service) panelGuildOf(channelID string) (string, error) {
	s.mu.RLock()
	guildID, ok := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("app: unknown channel %s", channelID)
	}
	return guildID, nil
}

// writeOwnCell is the one write path for calls: checks what receivers will
// check, signs at the next revision, applies here, and queues for the wire.
// The caller holds panelOut.write.
func (s *Service) writeOwnCell(channelID, panelID string, slot uint16, kind string, body []byte) (panel.Cell, error) {
	return s.writeOwnCellVia(channelID, panelID, slot, kind, body, s.enqueuePanelCell)
}

// writeOwnCellVia is writeOwnCell with the step that hands the stored cell to
// the wire: the queue, or for a data cell the sender's floor (pushDataCell).
func (s *Service) writeOwnCellVia(channelID, panelID string, slot uint16, kind string, body []byte, send func(string, panel.Cell) error) (panel.Cell, error) {
	guildID, err := s.panelGuildOf(channelID)
	if err != nil {
		return panel.Cell{}, err
	}
	if err := s.mintBarred(guildID); err != nil {
		return panel.Cell{}, err
	}
	owner, ok := s.panelAnchor(guildID, channelID, panelID)
	if !ok {
		return panel.Cell{}, errPanelNotPanel
	}
	self := s.id.Fingerprint()
	if s.isMuted(guildID, self) {
		return panel.Cell{}, fmt.Errorf("app: you're muted in this guild")
	}
	if !s.canSendChannel(guildID, channelID, self) {
		return panel.Cell{}, fmt.Errorf("app: you can't post in this channel")
	}
	c, err := s.signPanelCell(guildID, channelID, panel.Cell{Panel: panelID, Slot: slot, Kind: kind, Body: body})
	if err != nil {
		return panel.Cell{}, err
	}
	env := s.panelAdmitEnv(guildID, channelID, owner, s.panelConfig(panelID, owner))
	if err := panel.Admit(env, c); err != nil {
		switch {
		case slot == panel.SlotConfig:
			return panel.Cell{}, errPanelNotOwner
		case slot == panel.SlotRemovals:
			return panel.Cell{}, errPanelNoRemove
		case errors.Is(err, panel.ErrBody) && panel.IsData(kind):
			return panel.Cell{}, errPanelBadData
		case errors.Is(err, panel.ErrBody):
			return panel.Cell{}, errPanelBadItem
		default:
			return panel.Cell{}, errPanelNoWrite
		}
	}
	// A full queue refuses the write before it is stored. Stored first, the
	// caller would be told it failed while this device kept it, drew it and
	// served it by sync: a bot that retries would then write it twice.
	if !s.panelQueueRoom(channelID, panel.KeyOf(c)) {
		return panel.Cell{}, errPanelBusy
	}
	if stored, err := s.admitPanelCell(guildID, channelID, c, true); err != nil {
		return panel.Cell{}, err
	} else if !stored {
		return panel.Cell{}, errPanelNoWrite
	}
	if err := send(channelID, c); err != nil {
		return panel.Cell{}, err
	}
	return c, nil
}

// PanelSettings is what the owner sets: the title, whether any member may
// add items, the default grouping, and the listed writers by fingerprint.
type PanelSettings struct {
	Title   string        `json:"title"`
	Open    bool          `json:"open"`
	Group   string        `json:"group"`
	Writers []PanelWriter `json:"writers"`
	// Widgets replaces the panel's widget list (§11) when given; absent, the
	// list held is kept, so the settings sheet, which does not edit it, does
	// not wipe a dashboard. An empty list makes the panel a status list again.
	Widgets *[]panel.Widget `json:"widgets,omitempty"`
}

// PanelWriter is one listed writer.
type PanelWriter struct {
	Fingerprint string `json:"fingerprint"`
	Slots       int    `json:"slots"`
	Name        string `json:"name,omitempty"`
}

// PanelCreate posts a panel's anchor in a channel and writes its first
// config, and returns the panel's id. The anchor is an ordinary message: its
// text is what a build without panels shows. It needs what posting in the
// channel needs, of a person and of a marked bot alike (§4, §7); SendMessage
// asks it here and the live lane asks it on every receiver.
func (s *Service) PanelCreate(channelID, title string) (string, error) {
	s.panelOut.write.Lock()
	defer s.panelOut.write.Unlock()
	if _, err := s.panelGuildOf(channelID); err != nil {
		return "", err
	}
	title = panel.Clean(title, panel.MaxTitle)
	if title == "" {
		title = "Projects"
	}
	text := strings.TrimSuffix(title, ".") + " panel — update Concord to see it live.\n" + panel.Marker
	m, err := s.SendMessage(channelID, text, "", "")
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]any{"title": title})
	if _, err := s.writeOwnCell(channelID, m.ID, panel.SlotConfig, panel.KindConfig, body); err != nil {
		return m.ID, err
	}
	return m.ID, nil
}

// PanelConfigure rewrites a panel's settings. Owner only.
func (s *Service) PanelConfigure(channelID, panelID string, set PanelSettings) error {
	s.panelOut.write.Lock()
	defer s.panelOut.write.Unlock()
	guildID, err := s.panelGuildOf(channelID)
	if err != nil {
		return err
	}
	owner, ok := s.panelAnchor(guildID, channelID, panelID)
	if !ok {
		return errPanelNotPanel
	}
	if !bytes.Equal(owner, s.PublicKey()) {
		return errPanelNotOwner
	}
	title := panel.Clean(set.Title, panel.MaxTitle)
	switch set.Group {
	case "", "status", "release":
	default:
		set.Group = ""
	}
	if len(set.Writers) > panel.MaxAllow {
		return fmt.Errorf("app: a panel lists at most %d writers", panel.MaxAllow)
	}
	type allow struct {
		A    []byte `json:"a"`
		N    int    `json:"n"`
		Name string `json:"name,omitempty"`
	}
	cfg := struct {
		Title string          `json:"title,omitempty"`
		Open  bool            `json:"open,omitempty"`
		Group string          `json:"group,omitempty"`
		Allow []allow         `json:"allow,omitempty"`
		Ord   int64           `json:"ord,omitempty"`
		W     json.RawMessage `json:"w,omitempty"`
	}{Title: title, Open: set.Open, Group: set.Group}
	// The settings sheet does not edit the grid position (§12.3); a rewrite
	// that left it out would move the panel on every dashboard without
	// anyone having asked. Nor the widgets, unless they are given.
	cur := s.panelConfig(panelID, owner)
	if cur != nil {
		cfg.Ord = cur.Ord
	}
	total := 0
	for _, w := range set.Writers {
		key, ok := s.memberKey(guildID, w.Fingerprint)
		if !ok {
			return fmt.Errorf("app: %s is not a member of this guild", w.Fingerprint)
		}
		n := w.Slots
		if n <= 0 {
			n = 64
		}
		if n > panel.MaxSlotsAllow {
			n = panel.MaxSlotsAllow
		}
		total += n
		cfg.Allow = append(cfg.Allow, allow{A: key, N: n, Name: panel.Clean(w.Name, 40)})
	}
	if total > panel.MaxAllowTotal {
		return fmt.Errorf("app: writers' slots total at most %d", panel.MaxAllowTotal)
	}
	newKeys := make([][]byte, len(cfg.Allow))
	for i, a := range cfg.Allow {
		newKeys[i] = a.A
	}
	wantW := 0
	if set.Widgets != nil {
		ws, err := normalizeWidgets(*set.Widgets, len(cfg.Allow))
		if err != nil {
			return err
		}
		if len(ws) > 0 {
			cfg.W, _ = json.Marshal(ws)
		}
		wantW = len(ws)
	} else if cur != nil {
		// The widgets held, as their bytes: fields this build does not know
		// are kept. Each writer is named by its place in the allow list, so
		// a widget follows its writer's key to its new place, and one whose
		// writer is no longer listed goes.
		w, err := remapWidgets(s.panelConfigRawW(panelID, owner), cur.Allow, newKeys)
		if err != nil {
			return err
		}
		cfg.W = w
		wantW = len(panel.ParseWidgets(w))
	}
	body, _ := json.Marshal(cfg)
	if len(body) > panel.MaxOtherBody {
		return fmt.Errorf("app: those settings take %d bytes, and a panel's settings fit in %d; shorten titles or drop widgets", len(body), panel.MaxOtherBody)
	}
	if parsed, err := panel.ParseConfig(body); err != nil || len(parsed.W) != wantW {
		return fmt.Errorf("app: those settings do not fit a panel")
	}
	_, err = s.writeOwnCell(channelID, panelID, panel.SlotConfig, panel.KindConfig, body)
	return err
}

// memberKey is the account key of a member of guildID, by fingerprint.
func (s *Service) memberKey(guildID, fpr string) ([]byte, bool) {
	if fpr == s.id.Fingerprint() {
		return s.PublicKey(), true
	}
	creds, err := s.GuildMembers(guildID)
	if err != nil {
		return nil, false
	}
	for _, c := range creds {
		if accountFingerprintOf(c) == fpr {
			return accountKeyOf(c), true
		}
	}
	return nil, false
}

func itemBodyOf(it panel.Item) ([]byte, error) {
	b, err := json.Marshal(it)
	if err != nil {
		return nil, err
	}
	if _, ok := panel.ParseItem(b); !ok || len(b) > panel.MaxItemBody {
		return nil, errPanelBadItem
	}
	return b, nil
}

// PanelAddItem writes an item to this account's lowest free slot on the
// panel, and returns the slot.
func (s *Service) PanelAddItem(channelID, panelID string, it panel.Item) (int, error) {
	s.panelOut.write.Lock()
	defer s.panelOut.write.Unlock()
	body, err := itemBodyOf(it)
	if err != nil {
		return 0, err
	}
	guildID, err := s.panelGuildOf(channelID)
	if err != nil {
		return 0, err
	}
	owner, ok := s.panelAnchor(guildID, channelID, panelID)
	if !ok {
		return 0, errPanelNotPanel
	}
	cfg := s.panelConfig(panelID, owner)
	lo, hi, ok := panel.SlotRange(cfg, owner, s.PublicKey(), s.panelIsMember(guildID, s.PublicKey()))
	if !ok {
		return 0, errPanelNoWrite
	}
	mine, err := s.store.PanelCells(panelID, nil, 0, 0)
	if err != nil {
		return 0, err
	}
	// Slots a widget reads are data, even before their first push.
	used := cfg.BoundSlots(owner, s.PublicKey())
	for _, c := range mine {
		if bytes.Equal(c.Author, s.PublicKey()) && (len(c.Body) > 0 || panel.IsData(c.Kind)) {
			used[c.Slot] = true
		}
	}
	s.panelOut.mu.Lock()
	if q := s.panelOut.queues[channelID]; q != nil {
		for _, c := range q.cells {
			if c.Panel == panelID && len(c.Body) > 0 {
				used[c.Slot] = true
			}
		}
	}
	s.panelOut.mu.Unlock()
	for slot := lo; slot <= hi; slot++ {
		if !used[slot] {
			if _, err := s.writeOwnCell(channelID, panelID, slot, panel.KindItem, body); err != nil {
				return 0, err
			}
			return int(slot), nil
		}
	}
	return 0, errPanelFull
}

// PanelUpdateItem rewrites this account's own item in slot at the next
// revision. An item with no title clears the slot.
func (s *Service) PanelUpdateItem(channelID, panelID string, slot int, it panel.Item) error {
	s.panelOut.write.Lock()
	defer s.panelOut.write.Unlock()
	if slot < int(panel.FirstDataSlot) || slot > math.MaxUint16 {
		return errPanelNoSuchRow
	}
	var body []byte
	if strings.TrimSpace(it.T) != "" {
		b, err := itemBodyOf(it)
		if err != nil {
			return err
		}
		body = b
	}
	// An item does not write over a register this account pushes data to,
	// as a push does not write over an item (PanelPush).
	if held, ok, err := s.store.PanelCell(panelID, s.PublicKey(), uint16(slot)); err != nil {
		return err
	} else if ok && panel.IsData(held.Kind) {
		return errPanelSlotData
	}
	_, err := s.writeOwnCell(channelID, panelID, uint16(slot), panel.KindItem, body)
	return err
}

// PanelRemoveItem hides another author's item: an entry in this account's
// own removal list at the revision held now. The owner may, and anyone
// holding Manage Messages, a marked bot included. author is the writer's key
// in base64, as Panel returns it, or its fingerprint.
func (s *Service) PanelRemoveItem(channelID, panelID, author string, slot int) error {
	s.panelOut.write.Lock()
	defer s.panelOut.write.Unlock()
	guildID, err := s.panelGuildOf(channelID)
	if err != nil {
		return err
	}
	owner, ok := s.panelAnchor(guildID, channelID, panelID)
	if !ok {
		return errPanelNotPanel
	}
	if !bytes.Equal(owner, s.PublicKey()) && !s.panelMayRemove(guildID, s.PublicKey()) {
		return errPanelNoRemove
	}
	key, err := base64.StdEncoding.DecodeString(author)
	if err != nil || len(key) != 32 {
		k, ok := s.memberKey(guildID, author)
		if !ok {
			return errPanelNoSuchRow
		}
		key = k
	}
	if slot < int(panel.FirstDataSlot) || slot > math.MaxUint16 {
		return errPanelNoSuchRow
	}
	target, ok, err := s.store.PanelCell(panelID, key, uint16(slot))
	if err != nil {
		return err
	}
	if !ok {
		return errPanelNoSuchRow
	}
	// The list as held, without entries the registers have moved past, and
	// with this one at the revision held now.
	var list []panel.Removal
	if held, ok, _ := s.store.PanelCell(panelID, s.PublicKey(), panel.SlotRemovals); ok && held.Kind == panel.KindRm {
		for _, e := range panel.ParseRemovals(held.Body) {
			if bytes.Equal(e.A, key) && e.S == uint16(slot) {
				continue
			}
			if cur, ok, _ := s.store.PanelCell(panelID, e.A, e.S); ok && cur.Rev > e.R {
				continue
			}
			list = append(list, e)
		}
	}
	list = append(list, panel.Removal{A: key, S: uint16(slot), R: target.Rev})
	if len(list) > panel.MaxRmEntries {
		list = list[len(list)-panel.MaxRmEntries:]
	}
	body, _ := json.Marshal(panel.Removals{Rm: list})
	_, err = s.writeOwnCell(channelID, panelID, panel.SlotRemovals, panel.KindRm, body)
	return err
}

// PanelInfo is a panel as the page and bots read it. It carries no revision
// (see the top of this file).
type PanelInfo struct {
	ID        string          `json:"id"`
	ChannelID string          `json:"channelId"`
	Owner     string          `json:"owner"` // fingerprint
	Mine      bool            `json:"mine"`
	Title     string          `json:"title"`
	Open      bool            `json:"open"`
	Group     string          `json:"group"`
	HasConfig bool            `json:"hasConfig"`
	Pinned    bool            `json:"pinned"`
	Sent      int64           `json:"sent"` // unix ms
	Ord       int64           `json:"ord"`  // the config's place in a dashboard grid
	CanWrite  bool            `json:"canWrite"`
	CanRemove bool            `json:"canRemove"`
	Writers   []PanelWriter   `json:"writers"`
	Items     []PanelItemInfo `json:"items"`
	Unknown   int             `json:"unknown"` // registers of kinds this build does not draw
	// Widgets is the panel's widget list with each one's data (§11); empty
	// for a status-list panel.
	Widgets []PanelWidgetInfo `json:"widgets"`
}

// PanelItemInfo is one item.
type PanelItemInfo struct {
	Author    string     `json:"author"` // key, base64
	AuthorFpr string     `json:"authorFpr"`
	Slot      int        `json:"slot"`
	At        int64      `json:"at"` // the author's time, unix ms, never past now
	Mine      bool       `json:"mine"`
	Item      panel.Item `json:"item"`
}

// Panel returns one panel as this device draws it.
func (s *Service) Panel(channelID, panelID string) (PanelInfo, error) {
	v, ok, err := s.PanelView(channelID, panelID)
	if err != nil {
		return PanelInfo{}, err
	}
	if !ok {
		return PanelInfo{}, errPanelNotPanel
	}
	guildID, _ := s.panelGuildOf(channelID)
	self := s.PublicKey()
	m, _, _ := s.store.MessageByID(panelID)
	out := PanelInfo{
		ID: panelID, ChannelID: channelID, Owner: identity.FingerprintOf(v.Owner),
		Mine: bytes.Equal(v.Owner, self), Title: v.Title, Open: v.Open, Group: v.Group,
		HasConfig: v.HasConfig, Pinned: m.Pinned, Sent: m.Sent.UnixMilli(),
		Writers: []PanelWriter{}, Items: make([]PanelItemInfo, 0, len(v.Items)), Unknown: len(v.Unknown),
	}
	cfg := s.panelConfig(panelID, v.Owner)
	if cfg != nil {
		out.Ord = cfg.Ord
	}
	_, _, out.CanWrite = panel.SlotRange(cfg, v.Owner, self, s.panelIsMember(guildID, self))
	out.CanRemove = out.Mine || s.panelMayRemove(guildID, self)
	for _, w := range v.Writers {
		out.Writers = append(out.Writers, PanelWriter{Fingerprint: identity.FingerprintOf(w.Key), Slots: w.N, Name: w.Name})
	}
	now := time.Now().UnixMilli()
	itemInfo := func(it panel.ItemView) PanelItemInfo {
		return PanelItemInfo{
			Author: base64.StdEncoding.EncodeToString(it.Author), AuthorFpr: identity.FingerprintOf(it.Author),
			Slot: int(it.Slot), At: min(it.At, now), Mine: bytes.Equal(it.Author, self), Item: it.Item,
		}
	}
	for _, it := range v.Items {
		out.Items = append(out.Items, itemInfo(it))
	}
	out.Widgets = widgetInfos(v.Widgets, self, now, itemInfo)
	return out, nil
}

// ChannelPanels returns the panels in a channel this device draws: pinned
// first, then newest, at most panel.MaxPanelsSync.
func (s *Service) ChannelPanels(channelID string) ([]PanelInfo, error) {
	ids, err := s.store.PanelsWithCells(channelID, panel.MaxPanelsSync)
	if err != nil {
		return nil, err
	}
	out := []PanelInfo{}
	for _, id := range ids {
		if p, err := s.Panel(channelID, id); err == nil {
			out = append(out, p)
		}
	}
	return out, nil
}

// PanelItemVersion is one earlier body of an item, as this device received it.
type PanelItemVersion struct {
	Item panel.Item `json:"item"`
	At   int64      `json:"at"`
}

// PanelItemVersions returns an item's kept earlier bodies, oldest first.
func (s *Service) PanelItemVersions(channelID, panelID, author string, slot int) ([]PanelItemVersion, error) {
	if _, err := s.Panel(channelID, panelID); err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(author)
	if err != nil || len(key) != 32 || slot < 0 || slot > math.MaxUint16 {
		return nil, errPanelNoSuchRow
	}
	vs, err := s.store.PanelVersions(panelID, key, uint16(slot))
	if err != nil {
		return nil, err
	}
	out := []PanelItemVersion{}
	for _, v := range vs {
		if it, ok := panel.ParseItem(v.Body); ok {
			out = append(out, PanelItemVersion{Item: it, At: v.At})
		}
	}
	return out, nil
}

// IsPanelAnchor reports whether a message is a panel anchor this device
// draws. Until 0.69.16 the bot bridge asked it before a bot's pin or delete;
// botPanelSkewRefusal judges those now, by the same rule. It is judged in
// the channel the row is in, whatever channel the caller names: a delete sent
// on another channel is dropped by every receiver but applied here, so the
// caller's channel must not be what decides.
func (s *Service) IsPanelAnchor(_ string, messageID string) bool {
	return s.panelAnchorHeld(messageID)
}

// panelAnchorHeld reports whether this device holds messageID as a panel
// anchor, in whichever channel and guild its row is.
func (s *Service) panelAnchorHeld(messageID string) bool {
	m, ok, err := s.store.MessageByID(messageID)
	if err != nil || !ok {
		return false
	}
	guildID, err := s.panelGuildOf(m.ChannelID)
	if err != nil {
		return false
	}
	_, ok = s.panelAnchor(guildID, m.ChannelID, messageID)
	return ok
}
