package app

import (
	"errors"
	"sort"
	"strconv"
	"strings"
)

// The reader-side bot rule (docs/MIGRATION-DISCORD.md 2.15).
//
// A link says that a person wrote a persona's messages, and every reader
// draws it from the consent the person's key signed. Until this rule the only
// thing keeping a bot from giving that consent was the bot RPC's human-only
// list on the bot's own machine, which a bot that is not run by this build
// never consults. So the rule now sits where the consent is read:
//
//   - a consent by a key the guild marks as a bot, or by the bridge's own
//     account, is not stored, and an entry resting on one is not honoured;
//   - a human key is never linked to a persona the mirror flags as a bot.
//
// Both are refusals on every honest reader, at claim ingest, at table ingest
// and at invite acceptance, and on the owner's own acts. The owner signs no
// edition the rule would drop, and an edition an older build signed with one
// in it is still stored and relayed byte for byte: only its entry goes
// undrawn. A bot persona gets its proper home once offers exist (a bot key,
// offered by the owner); until then it stays unlinked.

var (
	errLinkBotKey     = errors.New("app: this guild marks the account as a bot, and a bot cannot link itself to a person from the history")
	errLinkBridgeKey  = errors.New("app: the guild's bridge account is never linked to anyone from the history")
	errLinkBotPersona = errors.New("app: the mirror marks that name as a bot, and a person's account is never linked to a bot")
)

// linkBotKeyRefusal is why fpr's consent is refused in guildID, or nil: the
// guild marks the account as a bot, or it is the key of a bridge the guild's
// policy names, now or formerly.
func (s *Service) linkBotKeyRefusal(guildID, fpr string) error {
	if fpr == "" {
		return nil
	}
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	bot := ok && st.IsBot(fpr)
	s.mu.RUnlock()
	if bot {
		return errLinkBotKey
	}
	for net := range bridgeNets {
		p := s.bridgePolicy(guildID, net)
		if p == nil {
			continue
		}
		if fingerprintOfKey(p.Bridge) == fpr {
			return errLinkBridgeKey
		}
		for _, f := range p.Former {
			if fingerprintOfKey(f.Key) == fpr {
				return errLinkBridgeKey
			}
		}
	}
	return nil
}

// botPersonaAuthor reports whether the author slot is a persona the mirror
// flags as a bot: a persona id the table maps to it carries a record, signed
// by the bridge in force, that says bot.
func (s *Service) botPersonaAuthor(guildID string, pidsOf map[int][]string, author int) bool {
	pids := pidsOf[author]
	if len(pids) == 0 {
		return false
	}
	for net := range bridgeNets {
		p := s.bridgePolicy(guildID, net)
		if p == nil {
			continue
		}
		for _, pid := range pids {
			if per := s.personaFor(guildID, net, pid, p.Bridge); per != nil && per.Bot {
				return true
			}
		}
	}
	return false
}

// pidsByAuthor inverts a view's persona map.
func pidsByAuthor(byPid map[string]int) map[int][]string {
	out := make(map[int][]string, len(byPid))
	for pid, ix := range byPid {
		out[ix] = append(out[ix], pid)
	}
	return out
}

// linkRefusal is the whole rule for one consent: fpr's key on author of the
// view's archive. The owner's own located export also knows which authors
// were bots, and his device refuses those as well; other readers rely on the
// mirror's records.
func (s *Service) linkRefusal(guildID string, v linkView, author int, fpr string) error {
	if err := s.linkBotKeyRefusal(guildID, fpr); err != nil {
		return err
	}
	if s.botPersonaAuthor(guildID, pidsByAuthor(v.Personas), author) {
		return errLinkBotPersona
	}
	if s.effectiveOwner(guildID) == s.id.Fingerprint() {
		if amap, err := s.loadAuthorMap(guildID); err == nil && amap != nil && amap.Chronicle == v.Chronicle {
			if e, ok := amap.author(author); ok && e.Bot {
				return errLinkBotPersona
			}
		}
	}
	return nil
}

// linkBotToken is what the cached link view depends on of this rule: the
// guild's governance generation (bot marks fold there), the guild's persona
// generation (a persona's bot flag) and the bridge keys.
func (s *Service) linkBotToken(guildID string) string {
	s.mu.RLock()
	gen := s.govGen[guildID]
	s.mu.RUnlock()
	pgen := s.personaGen(guildID)
	var keys []string
	for net := range bridgeNets {
		if p := s.bridgePolicy(guildID, net); p != nil {
			keys = append(keys, fingerprintOfKey(p.Bridge))
			for _, f := range p.Former {
				keys = append(keys, fingerprintOfKey(f.Key))
			}
		}
	}
	sort.Strings(keys)
	return strconv.FormatUint(gen, 10) + "/" + strconv.FormatUint(pgen, 10) + "/" + strings.Join(keys, ",")
}
