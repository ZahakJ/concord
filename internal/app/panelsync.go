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
// differs, its cells in key order, inside a byte budget, and names the panels
// it cut short. The requester admits each cell exactly as a live one, without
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

// panelDigest is this device's digest of a panel.
func (s *Service) panelDigest(panelID string) (string, bool) {
	tr, err := s.store.PanelTriples(panelID)
	if err != nil {
		return "", false
	}
	return panel.Digest(tr), true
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
			if d, ok := s.panelDigest(id); ok {
				have[id] = panelHave{D: d, After: s.panelResume.get(p, id)}
			}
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

// servePanelCells is the responder's half: the cells the requester lacks,
// and the panels cut short. It serves only cells it would admit itself now,
// so a config that has unlisted an author stops their cells spreading.
func (s *Service) servePanelCells(guild domain.Guild, reqFpr string, have map[string]panelHave, budget int) ([]panel.Cell, []string) {
	var out []panel.Cell
	var cut []string
	left := min(budget, panelSyncBudget)
	for _, ch := range s.panelSyncChannels(guild) {
		if !s.canSeeChannel(guild.ID, ch, reqFpr) {
			continue
		}
		ids, err := s.store.PanelsWithCells(ch, panel.MaxPanelsSync)
		if err != nil {
			continue
		}
		for _, id := range ids {
			if left <= 0 {
				cut = append(cut, id)
				continue
			}
			owner, ok := s.panelAnchor(guild.ID, ch, id)
			if !ok {
				continue
			}
			mine, ok := s.panelDigest(id)
			h, asked := have[id]
			if !ok || (asked && h.D == mine && h.After == "") {
				continue
			}
			var afterA []byte
			var afterS uint16
			if asked && h.After != "" {
				afterA, afterS, _ = parseOrderKey(h.After)
			}
			cells, err := s.store.PanelCells(id, afterA, afterS, 0)
			if err != nil {
				continue
			}
			env := s.panelAdmitEnv(guild.ID, ch, owner, s.panelConfig(id, owner))
			for i, c := range cells {
				if panel.Admit(env, c) != nil || s.isBanned(guild.ID, accountFingerprintOf(c.Author)) {
					continue
				}
				raw, _ := json.Marshal(c)
				if len(raw) > left {
					if i > 0 || len(out) > 0 {
						cut = append(cut, id)
					}
					left = 0
					break
				}
				left -= len(raw)
				out = append(out, c)
			}
		}
	}
	return out, cut
}

// applySyncedCells admits the cells a sync answer carried, and keeps where
// to resume for each panel it cut short.
func (s *Service) applySyncedCells(guildID string, p peer.ID, cells []panel.Cell, cut []string) {
	isCut := map[string]bool{}
	for _, id := range cut {
		isCut[id] = true
	}
	last := map[string]string{}
	seen := map[string]bool{}
	stored, refused := 0, 0
	for _, c := range cells {
		seen[c.Panel] = true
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
	for id := range seen {
		if isCut[id] {
			s.panelResume.set(p, id, last[id])
		} else {
			s.panelResume.set(p, id, "")
		}
	}
	for id := range isCut {
		if !seen[id] {
			s.panelResume.set(p, id, "")
		}
	}
}
