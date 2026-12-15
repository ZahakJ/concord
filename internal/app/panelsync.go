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
// Restricted channels are not served here yet: their cells reach members by
// the live lane and the mailbox only, until they travel sealed under the
// channel key as their rows do.

// panelHave is what the requester holds of one panel.
type panelHave struct {
	D     string `json:"d"`            // panel.Digest of its registers
	After string `json:"af,omitempty"` // resume after this panel.OrderKey
}

// panelSyncBudget bounds the cell bytes in one answer. The rest is cut and
// asked for again.
const panelSyncBudget = 192 << 10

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

// panelSyncChannels are the channels of a guild whose panel cells travel by
// sync: those not restricted.
func (s *Service) panelSyncChannels(guild domain.Guild) []string {
	var out []string
	for _, ch := range guild.Channels {
		if !s.channelRestricted(guild.ID, ch.ID) {
			out = append(out, ch.ID)
		}
	}
	return out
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

// panelSyncHave builds the requester's half.
func (s *Service) panelSyncHave(guild domain.Guild, p peer.ID) map[string]panelHave {
	have := map[string]panelHave{}
	for _, ch := range s.panelSyncChannels(guild) {
		ids, err := s.store.PanelsWithCells(ch, panel.MaxPanelsSync)
		if err != nil {
			continue
		}
		for _, id := range ids {
			owner, ok := s.panelAnchor(guild.ID, ch, id)
			if !ok {
				continue
			}
			s.prunePanel(guild.ID, ch, id, owner)
			cells, err := s.panelServable(guild.ID, ch, id, owner)
			if err != nil {
				continue
			}
			have[id] = panelHave{D: panel.DigestOf(guild.ID, ch, cells), After: s.panelResume.get(p, id)}
		}
	}
	return have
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

// servePanelCells is the responder's half: the cells the requester lacks, the
// panels whose resume point it should keep (cut), and whether more is left
// than this answer had room for. It serves only cells it would admit itself
// now, so a config that has unlisted an author stops their cells spreading.
func (s *Service) servePanelCells(guild domain.Guild, reqFpr string, have map[string]panelHave, budget int) (out []panel.Cell, cut []string, more bool) {
	left := min(budget, panelSyncBudget)
	keep := func(id string) {
		if len(cut) < panelCutMax {
			cut = append(cut, id)
			left -= len(id) + 3
		}
	}
	for _, ch := range s.panelSyncChannels(guild) {
		if !s.canSeeChannel(guild.ID, ch, reqFpr) {
			continue
		}
		ids, err := s.store.PanelsWithCells(ch, panel.MaxPanelsSync)
		if err != nil {
			continue
		}
		for _, id := range ids {
			owner, ok := s.panelAnchor(guild.ID, ch, id)
			if !ok {
				continue
			}
			cells, err := s.panelServable(guild.ID, ch, id, owner)
			if err != nil {
				continue
			}
			h, asked := have[id]
			if asked && h.After == "" && h.D == panel.DigestOf(guild.ID, ch, cells) {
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
				if !panel.Verify(guild.ID, ch, c) {
					continue
				}
				raw, _ := json.Marshal(c)
				if len(raw)+1 > left {
					more = true
					if i > 0 || (asked && h.After != "") {
						keep(id)
					}
					left = 0
					break
				}
				left -= len(raw) + 1
				out = append(out, c)
			}
		}
	}
	return out, cut, more
}

// applySyncedCells admits the cells a sync answer carried, and keeps where
// to resume for each panel it cut short.
func (s *Service) applySyncedCells(guildID string, p peer.ID, cells []panel.Cell, cut []string) {
	isCut := map[string]bool{}
	for i, id := range cut {
		if i == panelCutMax {
			break
		}
		isCut[id] = true
	}
	last := map[string]string{}
	stored, refused := 0, 0
	for _, c := range cells {
		m, ok, err := s.store.MessageByID(c.Panel)
		if err != nil || !ok {
			continue
		}
		s.mu.RLock()
		g := s.channelToGuild[m.ChannelID]
		s.mu.RUnlock()
		if g != guildID || s.channelRestricted(guildID, m.ChannelID) || !s.canSeeChannel(guildID, m.ChannelID, s.id.Fingerprint()) {
			continue
		}
		if ok, _ := s.admitPanelCell(guildID, m.ChannelID, c, false); ok {
			stored++
		} else {
			refused++
		}
		last[c.Panel] = panel.OrderKey(c.Author, c.Slot)
	}
	s.panelStats.add(0, refused, stored, 0)
	s.panelResume.settle(p, isCut)
	for id := range isCut {
		if last[id] != "" {
			s.panelResume.set(p, id, last[id])
		}
	}
}
