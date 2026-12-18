package app

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"sync"

	"github.com/ZahakJ/concord/internal/textnorm"
)

// The name guard (docs/MIGRATION-DISCORD.md 2.16).
//
// A seated member's shown name (the nickname in the guild, else the profile
// name) collides when its fold (textnorm.NameFold) equals the fold of
//
//   - a name in the guild's history: an archived author, or a persona the
//     mirror publishes, of which the member is not the confirmed link;
//   - the owner's shown name;
//   - the shown name of an account the guild marks as a bot, or the bridge's;
//   - the shown name of a member seated earlier.
//
// A colliding member is drawn with four characters of the account's
// fingerprint after the name, in the same muted ink on rows, in the roster
// and in mentions, and the card says, in words, whom the member is not. The
// mark accuses nobody: it only makes two things with one name tell apart. The
// persona's holder, the owner and the earlier member are drawn plainly.
//
// It is a drawing rule over state every member holds. Nothing is signed or
// stored for it but this device's own record of the order it first saw each
// member seated (seatOrder), and it costs one map lookup per member, which
// is what the roster hands the rows: no row computes anything.

// NameGuard is what a member's name is drawn with when it collides.
type NameGuard struct {
	// Mark is the four fingerprint characters drawn after the name.
	Mark string `json:"mark"`
	// Kind is what the name collides with: "archive" (an archived author),
	// "mirror" (a persona the mirror publishes), "owner", "bot" or "member"
	// (a member seated earlier).
	Kind string `json:"kind"`
	// Name is that other name as it is shown; Author its archive slot when
	// Kind is "archive" (the card links to it), else -1; Other its account
	// for "owner", "bot" and "member".
	Name   string `json:"name"`
	Author int    `json:"author"`
	Other  string `json:"other,omitempty"`
}

// guardMark is the fingerprint's first group.
func guardMark(fpr string) string {
	if i := strings.IndexByte(fpr, ' '); i > 0 {
		return fpr[:i]
	}
	if len(fpr) > 4 {
		return fpr[:4]
	}
	return fpr
}

// historyName is one name of the history under one fold.
type historyName struct {
	name   string
	author int    // archive slot, or -1 for a mirror persona with none
	pid    string // the persona, for a mirror name
}

// historyFolds is a guild's history names by fold, kept while the archive,
// the table and the persona records are what they were.
type historyFolds struct {
	key   string
	folds map[string][]historyName
}

type nameGuardState struct {
	mu       sync.Mutex
	history  map[string]historyFolds
	building map[string]*sync.Mutex          // guild -> one history build at a time
	seats    map[string]map[string]seatEntry // guild -> account -> seat
	personas map[string]personaName          // guild|net|pid -> its name at a seq
	pgen     map[string]uint64               // guild -> persona generation
	folds    map[string]string               // name -> NameFold(name)
}

// seatEntry is when this device first saw an account seated under the name
// whose fold is F.
type seatEntry struct {
	R int    `json:"r"`
	F string `json:"f"`
}

// personaName is a persona record's name as this device verified it.
type personaName struct {
	seq    int64
	signer string
	name   string
}

// The order as first built ranked the account alone, so an early member who
// renamed onto a later member's name was drawn as the earlier one; the
// "nameguard.seats." values it wrote are not read.
func seatOrderSetting(guildID string) string { return "nameguard.seats2." + guildID }

// maxFoldCache bounds the name -> fold cache; past it the cache starts over.
const maxFoldCache = 16384

// foldName is textnorm.NameFold, remembered by name string: a roster refresh
// folds each member's name once per distinct name, not once per refresh.
func (s *Service) foldName(name string) string {
	g := &s.nameGuard
	g.mu.Lock()
	f, ok := g.folds[name]
	g.mu.Unlock()
	if ok {
		return f
	}
	f = textnorm.NameFold(name)
	g.mu.Lock()
	if g.folds == nil || len(g.folds) >= maxFoldCache {
		g.folds = map[string]string{}
	}
	g.folds[name] = f
	g.mu.Unlock()
	return f
}

// personaGen is the guild's persona generation: it moves whenever a persona
// record is stored, and nothing else does.
func (s *Service) personaGen(guildID string) uint64 {
	g := &s.nameGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pgen[guildID]
}

func (s *Service) bumpPersonaGen(guildID string) {
	g := &s.nameGuard
	g.mu.Lock()
	if g.pgen == nil {
		g.pgen = map[string]uint64{}
	}
	g.pgen[guildID]++
	g.mu.Unlock()
}

// guildHistoryFolds folds every name in the guild's history once, and again
// only when this guild's archive, table, bridge or persona records change.
// One build runs per guild at a time; the others wait for it and take its
// result.
func (s *Service) guildHistoryFolds(guildID string, v linkView) map[string][]historyName {
	var bridges []*BridgePolicy
	key := v.Chronicle + "|" + v.TableID
	for net := range bridgeNets {
		if p := s.bridgePolicy(guildID, net); p != nil {
			bridges = append(bridges, p)
			key += "|" + net + ":" + fingerprintOfKey(p.Bridge)
		}
	}
	key += "|" + strconv.FormatUint(s.personaGen(guildID), 10)
	g := &s.nameGuard
	g.mu.Lock()
	if h, ok := g.history[guildID]; ok && h.key == key {
		g.mu.Unlock()
		return h.folds
	}
	if g.building == nil {
		g.building = map[string]*sync.Mutex{}
	}
	bm := g.building[guildID]
	if bm == nil {
		bm = &sync.Mutex{}
		g.building[guildID] = bm
	}
	g.mu.Unlock()
	bm.Lock()
	defer bm.Unlock()
	g.mu.Lock()
	if h, ok := g.history[guildID]; ok && h.key == key {
		g.mu.Unlock()
		return h.folds
	}
	g.mu.Unlock()

	folds := map[string][]historyName{}
	add := func(name string, author int, pid string) {
		if f := s.foldName(name); f != "" {
			for _, h := range folds[f] {
				if h.author == author && author >= 0 {
					return
				}
			}
			folds[f] = append(folds[f], historyName{name: name, author: author, pid: pid})
		}
	}
	authors := v.Authors
	if len(authors) == 0 {
		if m, _, ok := s.guildChronicle(guildID); ok {
			authors = m.Authors
		}
	}
	for i, a := range authors {
		add(a.Name, i, "")
	}
	// The mirror's personas, as the bridge in force signed them. A persona
	// the table maps to an author is that author. A record is verified once
	// per sequence number: a stored row whose signer and seq this device has
	// already verified is read by the name it had.
	for _, p := range bridges {
		rows, err := s.store.BridgePersonas(guildID, maxPersonas)
		if err != nil {
			continue
		}
		bkey := string(p.Bridge)
		for _, r := range rows {
			if r.Net != p.Net || string(r.Signer) != bkey {
				continue
			}
			ck := guildID + "|" + r.Net + "|" + r.PID
			g.mu.Lock()
			pn, hit := g.personas[ck]
			g.mu.Unlock()
			if !hit || pn.seq != r.Seq || pn.signer != bkey {
				per, by, err := decodePersona(guildID, r.Raw)
				if err != nil || !bytes.Equal(by, p.Bridge) || per.Pid != r.PID {
					continue
				}
				pn = personaName{seq: r.Seq, signer: bkey, name: per.Name}
				g.mu.Lock()
				if g.personas == nil || len(g.personas) >= 4*maxPersonas {
					g.personas = map[string]personaName{}
				}
				g.personas[ck] = pn
				g.mu.Unlock()
			}
			ix := -1
			if a, ok := v.Personas[r.PID]; ok {
				ix = a
			}
			add(pn.name, ix, r.PID)
		}
	}
	g.mu.Lock()
	if g.history == nil {
		g.history = map[string]historyFolds{}
	}
	g.history[guildID] = historyFolds{key: key, folds: folds}
	g.mu.Unlock()
	return folds
}

// seatRanks is this device's order of first seeing each seated account in
// the guild under the name it goes by now: the accounts present the first
// time it looked share rank 0, every later sighting takes the next rank, and
// so does an account whose name's fold changes. Taking someone's name later
// is a later sighting, however early the account came. An account that is
// no longer seated is forgotten, so one who leaves and returns is seated
// anew.
func (s *Service) seatRanks(guildID string, folds map[string]string) map[string]int {
	g := &s.nameGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seats == nil {
		g.seats = map[string]map[string]seatEntry{}
	}
	seats, ok := g.seats[guildID]
	if !ok {
		seats = map[string]seatEntry{}
		if raw, err := s.store.GetSetting(seatOrderSetting(guildID)); err == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), &seats)
		}
		g.seats[guildID] = seats
	}
	if len(folds) > 0 {
		next, changed := 0, false
		for _, e := range seats {
			if e.R+1 > next {
				next = e.R + 1
			}
		}
		for f, fold := range folds {
			if e, ok := seats[f]; !ok || e.F != fold {
				seats[f] = seatEntry{R: next, F: fold}
				changed = true
			}
		}
		for f := range seats {
			if _, now := folds[f]; !now {
				delete(seats, f)
				changed = true
			}
		}
		if changed {
			if b, err := json.Marshal(seats); err == nil {
				_ = s.store.SetSetting(seatOrderSetting(guildID), string(b))
			}
		}
	}
	out := make(map[string]int, len(seats))
	for f, e := range seats {
		out[f] = e.R
	}
	return out
}

// shownName is a member's name in the guild: the nickname, else the profile
// name.
func (s *Service) shownName(guildID, fpr, self string) string {
	if n := s.NickOf(guildID, fpr); n != "" {
		return n
	}
	if fpr == self {
		n, _ := s.store.GetSetting("display_name")
		return n
	}
	return s.ProfileName(fpr)
}

// guardInputs is everything the rule reads for one guild, gathered once.
type guardInputs struct {
	owner   string
	bots    map[string]bool
	names   map[string]string   // seated account -> shown name
	folds   map[string]string   // seated account -> fold of it
	byFold  map[string][]string // fold -> seated accounts
	ranks   map[string]int
	history map[string][]historyName
	holders map[int]string // archive slot -> its confirmed link's account
}

func (s *Service) gatherGuard(guildID string) (guardInputs, bool) {
	ms := s.guildMemberSet(guildID)
	if ms == nil {
		return guardInputs{}, false
	}
	in := guardInputs{
		owner:  s.effectiveOwner(guildID),
		bots:   map[string]bool{},
		names:  make(map[string]string, len(ms.list)),
		folds:  make(map[string]string, len(ms.list)),
		byFold: make(map[string][]string, len(ms.list)),
	}
	self := s.id.Fingerprint()
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	s.mu.RUnlock()
	for _, f := range ms.list {
		if ok && st.IsBot(f) {
			in.bots[f] = true
		}
		n := s.shownName(guildID, f, self)
		fold := s.foldName(n)
		in.names[f], in.folds[f] = n, fold
		if fold != "" {
			in.byFold[fold] = append(in.byFold[fold], f)
		}
	}
	for net := range bridgeNets {
		if p := s.bridgePolicy(guildID, net); p != nil {
			in.bots[fingerprintOfKey(p.Bridge)] = true
		}
	}
	in.ranks = s.seatRanks(guildID, in.folds)
	v := s.guildLinkView(guildID)
	in.history = s.guildHistoryFolds(guildID, v)
	in.holders = map[int]string{}
	for a, l := range v.Links {
		if !l.Unconfirmed {
			in.holders[a] = l.KeyFpr
		}
	}
	return in, true
}

// judge applies the rule to account fpr under the name whose fold is f, and
// returns the guard it is drawn with, or nil.
func (in guardInputs) judge(fpr, f string) *NameGuard {
	if f == "" || fpr == in.owner {
		return nil // the owner is drawn plainly, whatever the history holds
	}
	if hs := in.history[f]; len(hs) > 0 {
		held := false
		for _, h := range hs {
			if h.author >= 0 && in.holders[h.author] == fpr {
				held = true
				break
			}
		}
		if held {
			// The confirmed link goes by the name he is linked to, plainly,
			// whoever else reads the same.
			return nil
		}
		h := hs[0]
		kind := "archive"
		if h.author < 0 {
			kind = "mirror"
		}
		return &NameGuard{Mark: guardMark(fpr), Kind: kind, Name: h.name, Author: h.author}
	}
	if in.owner != "" && in.folds[in.owner] == f {
		return &NameGuard{Mark: guardMark(fpr), Kind: "owner", Name: in.names[in.owner], Author: -1, Other: in.owner}
	}
	same := in.byFold[f]
	for _, b := range same {
		if b != fpr && in.bots[b] {
			return &NameGuard{Mark: guardMark(fpr), Kind: "bot", Name: in.names[b], Author: -1, Other: b}
		}
	}
	// A member seated earlier, or at the same rank: two accounts this device
	// first saw together are both marked, as nothing here says which came
	// first and the mark is neutral.
	// A bot's name is the one guarded against people, by the rule above; a
	// person who shares it does not mark the bot.
	if in.bots[fpr] {
		return nil
	}
	mine, seated := in.ranks[fpr]
	var best *NameGuard
	bestRank := 0
	for _, o := range same {
		if o == fpr || in.bots[o] {
			continue
		}
		r, ok := in.ranks[o]
		if !ok || (seated && r > mine) {
			continue
		}
		if best == nil || r < bestRank || (r == bestRank && o < best.Other) {
			best = &NameGuard{Mark: guardMark(fpr), Kind: "member", Name: in.names[o], Author: -1, Other: o}
			bestRank = r
		}
	}
	return best
}

// NameGuards is the guard of every seated member of the guild whose name
// collides, by account. Members drawn plainly are absent.
func (s *Service) NameGuards(guildID string) map[string]NameGuard {
	in, ok := s.gatherGuard(guildID)
	if !ok {
		return nil
	}
	out := map[string]NameGuard{}
	for fpr, f := range in.folds {
		if g := in.judge(fpr, f); g != nil {
			out[fpr] = *g
		}
	}
	return out
}

// errNameCollides is the nickname field's refusal; its text is the reason.
type errNameCollides struct{ g NameGuard }

func (e errNameCollides) Error() string {
	switch e.g.Kind {
	case "archive":
		return "app: that reads the same as " + e.g.Name + ", a name from this guild's history; only the member linked to it may use it here"
	case "mirror":
		return "app: that reads the same as " + e.g.Name + ", a name on the mirrored guild; only the member linked to it may use it here"
	case "owner":
		return "app: that reads the same as the guild owner's name"
	case "bot":
		return "app: that reads the same as the name of a bot in this guild"
	}
	return "app: that reads the same as " + e.g.Name + ", who has gone by it here longer"
}

// NameClash is the guard a name would draw fpr with in the guild, or nil;
// what the nickname field asks as the member types, and refuses on.
func (s *Service) NameClash(guildID, fpr, name string) *NameGuard {
	if fpr == "" {
		fpr = s.id.Fingerprint()
	}
	in, ok := s.gatherGuard(guildID)
	if !ok {
		return nil
	}
	f := s.foldName(name)
	// A name the account does not go by yet would be a new sighting: later
	// than everyone's.
	if _, seated := in.ranks[fpr]; !seated || in.folds[fpr] != f {
		in.ranks[fpr] = 1 << 30
	}
	in.folds[fpr] = f
	if f != "" {
		in.byFold[f] = append(in.byFold[f], fpr)
	}
	return in.judge(fpr, f)
}

// ProfileNameClash lists, for a profile name the member is about to take,
// the guilds where it would be drawn with the mark. A profile name is global
// and is never refused; the editor says where it collides.
func (s *Service) ProfileNameClash(name string) []NameClashView {
	var out []NameClashView
	self := s.id.Fingerprint()
	for _, g := range s.Guilds() {
		if g.ID == "" || s.NickOf(g.ID, self) != "" {
			continue // a nickname shadows the profile name there
		}
		if c := s.NameClash(g.ID, self, name); c != nil {
			out = append(out, NameClashView{Guild: g.ID, GuildName: g.Name, Guard: *c})
		}
	}
	return out
}

// NameClashView is one guild where a profile name collides.
type NameClashView struct {
	Guild     string    `json:"guild"`
	GuildName string    `json:"guildName"`
	Guard     NameGuard `json:"guard"`
}

// refuseCollidingNick is the nickname path's check: a nickname that would
// collide is refused with the reason. Clearing a nickname is never refused.
func (s *Service) refuseCollidingNick(guildID, fpr, nick string) error {
	if nick == "" {
		return nil
	}
	if g := s.NameClash(guildID, fpr, nick); g != nil {
		return errNameCollides{*g}
	}
	return nil
}
