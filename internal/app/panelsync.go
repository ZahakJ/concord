package app

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
)

// Catching up on panel cells (docs/CHANNEL-PANELS.md §6.3).
//
// The requester names, for each panel it holds cells of, a digest of its
// registers and, after a cut-short answer, the register to resume after. The
// responder sends, for every panel it holds in a channel it serves (at most
// panel.MaxPanelsSync a channel, pinned first, then newest) whose digest
// differs, its cells in key order, inside a byte budget, and names the panel
// it cut short.
//
// Both sides digest only the cells they would serve now, each with its tie
// (panel.Digest). A cell a device holds but would not serve, an unlisted or
// banned author's, a demoted moderator's removals, its own write that no
// config admits yet, is in nobody's answer, so it must be in nobody's digest:
// counted, it would make two devices that can give each other nothing differ
// for good, and ship the whole panel between them on every pass. The requester admits each cell exactly as a live one, without
// the live lane's arrival gates. No trust in the responder is needed: a cell
// says under its author's signature how new it is, so any member may bring a
// newer cell and nobody can bring an older one.
//
// A restricted channel's panels are digested, served and pruned like any
// other, but only between two devices that may both read the channel by this
// device's fold, and its cells travel sealed under the channel key with the
// grant that opens it, as its rows do (sealPanelCells, openPanelCells).
//
// A requester names the panels whose cells it dropped for want of their
// anchor (its retention pruned an unpinned one, or it refused the row), and
// the responder skips them, so they are not sent again on every pass.

// panelHave is what the requester holds of one panel.
type panelHave struct {
	D     string `json:"d"`            // panel.Digest of its registers
	After string `json:"af,omitempty"` // resume after this panel.OrderKey
}

// panelSyncBudget bounds the cell bytes in one answer. The rest is cut and
// asked for again.
var panelSyncBudget = 192 << 10 // a var for tests only

type panelResume struct {
	mu    sync.Mutex
	after map[string]string // peer + "/" + panel -> order key
}

func (r *panelResume) get(p peer.ID, panelID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.after[string(p)+"/"+panelID]
}

func (r *panelResume) set(p peer.ID, panelID, key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.after == nil {
		r.after = map[string]string{}
	}
	if key == "" {
		delete(r.after, string(p)+"/"+panelID)
		return
	}
	if len(r.after) >= 4096 {
		clear(r.after)
	}
	r.after[string(p)+"/"+panelID] = key
}

// settle keeps p's resume points only for the panels its answer cut short.
// Any other panel was served to its end, or had nothing past the point: a
// point kept for it would make every later answer from p start there, and
// never bring a register before it that changes afterwards.
func (r *panelResume) settle(p peer.ID, cut map[string]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	prefix := string(p) + "/"
	for k := range r.after {
		if strings.HasPrefix(k, prefix) && !cut[k[len(prefix):]] {
			delete(r.after, k)
		}
	}
}

// panelChan is one channel whose panels travel by sync to or from a peer.
type panelChan struct {
	id         string
	restricted bool
}

// panelSyncChannels are the channels of a guild whose panel cells may pass
// between this device and the account peerFpr: every channel the peer may
// read, and a restricted one only when this device may read it too and its
// key heads are clear, the condition its rows are served under.
func (s *Service) panelSyncChannels(guild domain.Guild, peerFpr string) []panelChan {
	self := s.id.Fingerprint()
	var out []panelChan
	for _, ch := range guild.Channels {
		r := s.channelSealed(guild.ID, ch.ID)
		if !s.canSeeChannel(guild.ID, ch.ID, peerFpr) {
			continue
		}
		if r && (!s.headsClear(guild.ID, ch.ID) || !s.canSeeChannel(guild.ID, ch.ID, self)) {
			continue
		}
		out = append(out, panelChan{id: ch.ID, restricted: r})
	}
	return out
}

// panelDigest is the digest of what this device would serve of a panel. It
// reads the ties stored beside the cells and asks standing of each register,
// so no body but the config's is opened; a row from before the tie column
// sends it to the slow path once.
func (s *Service) panelDigest(guildID, ch, panelID string, owner []byte) (string, bool) {
	regs, err := s.store.PanelTriples(panelID)
	if err != nil {
		return "", false
	}
	env := s.panelAdmitEnv(guildID, ch, owner, s.panelConfig(panelID, owner))
	banned := map[string]bool{}
	keep := regs[:0]
	for _, r := range regs {
		if len(r.Tie) == 0 {
			cells, err := s.panelServable(guildID, ch, panelID, owner)
			if err != nil {
				return "", false
			}
			return panel.DigestOf(guildID, ch, cells), true
		}
		if panel.Standing(env, panel.Cell{Panel: panelID, Author: r.Author, Slot: r.Slot}) != nil {
			continue
		}
		b, asked := banned[string(r.Author)]
		if !asked {
			b = s.isBanned(guildID, accountFingerprintOf(r.Author))
			banned[string(r.Author)] = b
		}
		if !b {
			keep = append(keep, r)
		}
	}
	return panel.Digest(keep), true
}

// panelNoAnchor remembers, per peer and bounded, the panels whose cells this
// device dropped from that peer's answer for want of the anchor (B4): the row
// is not held, or is held and is no panel here. An id is kept only if it
// passed the envelope's cap on a panel id.
type panelNoAnchor struct {
	mu  sync.Mutex
	ids map[string][]string // peer -> panel ids, oldest first
}

const (
	panelNoAnchorPerPeer = 64
	panelNoAnchorPeers   = 256
)

func (n *panelNoAnchor) add(p peer.ID, id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ids == nil {
		n.ids = map[string][]string{}
	}
	l := n.ids[string(p)]
	for _, x := range l {
		if x == id {
			return
		}
	}
	if l == nil && len(n.ids) >= panelNoAnchorPeers {
		clear(n.ids)
	}
	if len(l) >= panelNoAnchorPerPeer {
		l = l[1:]
	}
	n.ids[string(p)] = append(l, id)
}

// list returns p's remembered panels that are still no panel here, and
// forgets the rest.
func (n *panelNoAnchor) list(p peer.ID, held func(string) bool) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.ids[string(p)]
	keep := l[:0]
	for _, id := range l {
		if !held(id) {
			keep = append(keep, id)
		}
	}
	if len(keep) == 0 {
		delete(n.ids, string(p))
		return nil
	}
	n.ids[string(p)] = keep
	return append([]string(nil), keep...)
}

// panelServable returns the cells of a panel this device would serve now, in
// key order: those whose author still has standing under the config and the
// governance held (panel.Standing), and is not banned. They were verified
// when they were stored; no signature is read here.
func (s *Service) panelServable(guildID, ch, panelID string, owner []byte) ([]panel.Cell, error) {
	cells, err := s.store.PanelCells(panelID, nil, 0, 0)
	if err != nil {
		return nil, err
	}
	env := s.panelAdmitEnv(guildID, ch, owner, s.panelConfig(panelID, owner))
	banned := map[string]bool{}
	out := cells[:0]
	for _, c := range cells {
		if panel.Standing(env, c) != nil {
			continue
		}
		b, asked := banned[string(c.Author)]
		if !asked {
			b = s.isBanned(guildID, accountFingerprintOf(c.Author))
			banned[string(c.Author)] = b
		}
		if !b {
			out = append(out, c)
		}
	}
	return out, nil
}

// panelSyncHave builds the requester's half: digests and resume points for
// the panels it may exchange with p, and the panels it lacks the anchor of.
// It first drops, in every channel, the cells that have lost their standing.
func (s *Service) panelSyncHave(guild domain.Guild, p peer.ID) (map[string]panelHave, []string) {
	for _, ch := range guild.Channels {
		ids, err := s.panelSyncIDs(guild.ID, ch.ID)
		if err != nil {
			continue
		}
		for _, id := range ids {
			if owner, ok := s.panelAnchor(guild.ID, ch.ID, id); ok {
				s.prunePanel(guild.ID, ch.ID, id, owner)
			}
		}
	}
	have := map[string]panelHave{}
	for _, ch := range s.panelSyncChannels(guild, s.presence(p).Fingerprint) {
		ids, err := s.panelSyncIDs(guild.ID, ch.id)
		if err != nil {
			continue
		}
		for _, id := range ids {
			owner, ok := s.panelAnchor(guild.ID, ch.id, id)
			if !ok {
				continue
			}
			if d, ok := s.panelDigest(guild.ID, ch.id, id, owner); ok {
				have[id] = panelHave{D: d, After: s.panelResume.get(p, id)}
			}
		}
	}
	skip := s.panelMissing.list(p, s.panelAnchorHeld)
	return have, skip
}

// panelSyncIDs are the panels of a channel that sync exchanges: the newest
// panel.MaxPanelsSync, or in a dashboard channel the grid's own selection
// (dashboardIDs) first, so that members' panels, which a dashboard invites,
// cannot starve the curated ones of their cells, then the newest others up
// to the same cap (a bot's fourth panel still syncs while there is room).
func (s *Service) panelSyncIDs(guildID, channelID string) ([]string, error) {
	newest, err := s.store.PanelsWithCells(channelID, panel.MaxPanelsSync)
	if err != nil || !s.channelIsDashboard(channelID) {
		return newest, err
	}
	ids, err := s.dashboardIDs(guildID, channelID)
	if err != nil {
		return nil, err
	}
	have := make(map[string]bool, len(ids))
	for _, id := range ids {
		have[id] = true
	}
	for _, id := range newest {
		if len(ids) >= panel.MaxPanelsSync {
			break
		}
		if !have[id] {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func parseOrderKey(k string) ([]byte, uint16, bool) {
	a, sl, ok := strings.Cut(k, ":")
	if !ok {
		return nil, 0, false
	}
	author, err := hex.DecodeString(a)
	if err != nil || len(author) != 32 {
		return nil, 0, false
	}
	b, err := hex.DecodeString(sl)
	if err != nil || len(b) != 2 {
		return nil, 0, false
	}
	return author, uint16(b[0])<<8 | uint16(b[1]), true
}

// panelCutMax bounds the panels one answer names as cut short. One is cut in
// the middle at most; the rest are panels the requester was resuming that
// this answer had no room for. The names are the responder's bytes to send,
// so they are few and are counted.
const panelCutMax = 16

// servePanelCells is the responder's half: the cells the requester lacks,
// those of restricted channels apart by channel for sealing, the panels whose
// resume point it should keep (cut), and whether more is left than this
// answer had room for. It serves only cells it would admit itself now, so a
// config that has unlisted an author stops their cells spreading.
func (s *Service) servePanelCells(guild domain.Guild, reqFpr string, have map[string]panelHave, skip []string, budget int) (out []panel.Cell, sealed map[string][]panel.Cell, cut []string, more bool) {
	left := min(budget, panelSyncBudget)
	keep := func(id string) {
		if len(cut) < panelCutMax {
			cut = append(cut, id)
			left -= len(id) + 3
		}
	}
	skipped := map[string]bool{}
	for i, id := range skip {
		if i == panelNoAnchorPerPeer {
			break
		}
		skipped[id] = true
	}
	for _, ch := range s.panelSyncChannels(guild, reqFpr) {
		ids, err := s.panelSyncIDs(guild.ID, ch.id)
		if err != nil {
			continue
		}
		for _, id := range ids {
			if skipped[id] {
				continue
			}
			owner, ok := s.panelAnchor(guild.ID, ch.id, id)
			if !ok {
				continue
			}
			h, asked := have[id]
			if asked && h.After == "" {
				if d, ok := s.panelDigest(guild.ID, ch.id, id, owner); ok && d == h.D {
					continue
				}
			}
			cells, err := s.panelServable(guild.ID, ch.id, id, owner)
			if err != nil {
				continue
			}
			if asked && h.After != "" {
				if afterA, afterS, ok := parseOrderKey(h.After); ok {
					at := panel.OrderKey(afterA, afterS)
					i := 0
					for i < len(cells) && panel.OrderKey(cells[i].Author, cells[i].Slot) <= at {
						i++
					}
					cells = cells[i:]
				}
			}
			if len(cells) == 0 {
				continue
			}
			if left <= 0 {
				// No room: say so, and let a requester that was part of the
				// way through this panel keep its place.
				more = true
				if asked && h.After != "" {
					keep(id)
				}
				continue
			}
			for i, c := range cells {
				if !panel.Verify(guild.ID, ch.id, c) {
					continue
				}
				raw, _ := json.Marshal(c)
				cost := len(raw) + 1
				if ch.restricted {
					cost = cost*4/3 + 1 // sealed, then base64 in the payload
				}
				if cost > left {
					more = true
					if i > 0 || (asked && h.After != "") {
						keep(id)
					}
					left = 0
					break
				}
				left -= cost
				if ch.restricted {
					if sealed == nil {
						sealed = map[string][]panel.Cell{}
					}
					sealed[ch.id] = append(sealed[ch.id], c)
				} else {
					out = append(out, c)
				}
			}
		}
	}
	return out, sealed, cut, more
}

// sealPanelCells seals each restricted channel's cells under a current key
// of that channel, with the grant that opens it, into the payload. A channel
// it cannot seal for is left out, and reported, so the answer says more.
//
// servePanelCells counted the cells; it cannot count the grant, which names
// every member allowed in the channel and may be hundreds of kilobytes. So the
// payload is measured again after each channel, as sealSyncPayload measures
// it for rows, and a channel that takes it past syncSealedCap is held back for
// the next round: an answer over the transport's limit reaches nobody, and
// would be built again, as large, on every pass.
func (s *Service) sealPanelCells(guildID string, p *syncPayload, sealed map[string][]panel.Cell, z *sealServer) (heldBack bool) {
	for ch, cells := range sealed {
		raw, _ := json.Marshal(cells)
		frame, grants, err := z.seal(ch, raw)
		if err != nil {
			heldBack = true
			continue
		}
		if p.SealedCells == nil {
			p.SealedCells = map[string][]byte{}
		}
		p.SealedCells[ch] = frame
		if p.Grants == nil {
			p.Grants = map[string][]json.RawMessage{}
		}
		addedGrant := false
		if len(grants) > 0 && len(p.Grants[ch]) == 0 {
			p.Grants[ch] = grants
			addedGrant = true
		} else if len(grants) > 0 {
			p.Grants[ch] = append(p.Grants[ch], grants...)
			addedGrant = true
		}
		if b, _ := json.Marshal(p); len(b) > syncSealedCap {
			delete(p.SealedCells, ch)
			if addedGrant {
				p.Grants[ch] = p.Grants[ch][:len(p.Grants[ch])-len(grants)]
				if len(p.Grants[ch]) == 0 {
					delete(p.Grants, ch)
				}
			}
			heldBack = true
		}
	}
	return heldBack
}

// openPanelCells is the requester's half for restricted channels: each sealed
// set opened under the channel's key, taken only when this device and the
// responder may both read the channel by this device's fold.
func (s *Service) openPanelCells(guildID string, p *syncPayload, servedBy string) map[string][]panel.Cell {
	out := map[string][]panel.Cell{}
	self := s.id.Fingerprint()
	for ch, frame := range p.SealedCells {
		if !s.channelSealed(guildID, ch) || !s.canSeeChannel(guildID, ch, self) || !s.canSeeChannel(guildID, ch, servedBy) {
			continue
		}
		opened, pt, v := s.openSealed(guildID, frame, p.eph)
		if v != frameOpened || opened != ch {
			continue
		}
		var cells []panel.Cell
		if json.Unmarshal(pt, &cells) != nil {
			continue
		}
		out[ch] = cells
	}
	return out
}

// applySyncedCells admits the cells a sync answer carried, in the clear for
// open channels and opened from their seal for restricted ones, and keeps
// where to resume for each panel it cut short. A cell whose anchor is not
// held is dropped and its panel remembered for p (panelNoAnchor).
func (s *Service) applySyncedCells(guildID string, p peer.ID, cells []panel.Cell, sealed map[string][]panel.Cell, cut []string) {
	isCut := map[string]bool{}
	for i, id := range cut {
		if i == panelCutMax {
			break
		}
		isCut[id] = true
	}
	last := map[string]string{}
	stored, refused := 0, 0
	self := s.id.Fingerprint()
	take := func(c panel.Cell, sealedIn string) {
		// The envelope first: nothing below, and nothing remembered for the
		// next request, may rest on a panel id of any length the responder
		// chose.
		if panel.CheckEnvelope(c) != nil {
			refused++
			return
		}
		m, ok, err := s.store.MessageByID(c.Panel)
		if err != nil {
			return
		}
		if !ok {
			s.panelMissing.add(p, c.Panel)
			return
		}
		s.mu.RLock()
		g := s.channelToGuild[m.ChannelID]
		s.mu.RUnlock()
		if g != guildID || !s.canSeeChannel(guildID, m.ChannelID, self) {
			return
		}
		// A restricted channel's cells are taken only from its seal, and a
		// sealed cell only for the channel its seal names.
		if r := s.channelSealed(guildID, m.ChannelID); r != (sealedIn != "") || (r && m.ChannelID != sealedIn) {
			return
		}
		// A row that is no panel here (deleted, unproven, its marker edited
		// away) takes no cell either, and is named to the
		// responder like a row not held, until it is a panel again.
		if _, ok := s.panelAnchor(guildID, m.ChannelID, c.Panel); !ok {
			s.panelMissing.add(p, c.Panel)
			return
		}
		if ok, _ := s.admitPanelCell(guildID, m.ChannelID, c, false); ok {
			stored++
		} else {
			refused++
		}
		last[c.Panel] = panel.OrderKey(c.Author, c.Slot)
	}
	for _, c := range cells {
		take(c, "")
	}
	for ch, cs := range sealed {
		for _, c := range cs {
			take(c, ch)
		}
	}
	s.panelStats.add(0, refused, stored, 0)
	s.panelResume.settle(p, isCut)
	for id := range isCut {
		if last[id] != "" {
			s.panelResume.set(p, id, last[id])
		}
	}
}
