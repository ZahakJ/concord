package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// The move record (docs/DISCORD-BRIDGE.md 14.2): for the owner and members
// with Manage guild, what the mirror brought over and who is who, while it
// runs and after it ends. Computed on this device from what every member's
// client already draws on rows and cards: the policy, the origins, the
// personas and the signed link table, and the renames this device saw.
// Nothing is published. Names only: no Discord id, persona id or message id
// leaves the core.

// moveRecordTop is how many unclaimed names the record names.
const moveRecordTop = 20

// moveRecordPictures bounds the portraits one answer carries: past it, rows
// go without, and are drawn with initials.
const moveRecordPictures = 2 << 20

var errMoveRecordAdmin = errors.New("app: only the owner and members with Manage guild see the move record")

// MoveRecordView is the whole section.
type MoveRecordView struct {
	// Mirror: the guild has a mirror policy, on, paused or ended.
	Mirror bool `json:"mirror"`
	// Space is the Discord guild's name, as the policy carries it.
	Space string `json:"space,omitempty"`
	// Started is the least start of every room, Paused the pause in force
	// (zero unless paused), Ended the end (zero unless ended); unix seconds.
	Started int64 `json:"started,omitempty"`
	Paused  int64 `json:"paused,omitempty"`
	Ended   int64 `json:"ended,omitempty"`
	// Channels is every room the viewer can see, ended ones included, in
	// the policy's order.
	Channels []MoveChannel `json:"channels"`
	// Claims is every link the rows draw, oldest confirmation first.
	Claims []MoveClaim `json:"claims"`
	// Unclaimed counts the names the rows do not draw as a member, bots
	// left out; UnclaimedTop names the ones with the most mirrored messages.
	Unclaimed    int        `json:"unclaimed"`
	UnclaimedTop []MoveName `json:"unclaimedTop"`
	// Renames is each persona whose name changed: from the export's name,
	// and the renames this device saw. Newest change first.
	Renames []MoveRename `json:"renames"`

	// perPid is the honoured mirrored messages by persona id, for People's
	// counts (ChroniclePeople). Never sent: no persona id leaves the core.
	perPid map[string]int
}

// MoveChannel is one room's share: the messages this device holds that the
// mirror brought over and that are still honoured, and the messages the
// guild's archive put in front of the channel. First and Last span both.
type MoveChannel struct {
	Channel  string `json:"channel"`
	Ended    bool   `json:"ended,omitempty"`
	Messages int    `json:"messages"`
	Archived int    `json:"archived,omitempty"`
	First    int64  `json:"first,omitempty"` // unix milliseconds
	Last     int64  `json:"last,omitempty"`
}

// MoveClaim is one name drawn as a member.
type MoveClaim struct {
	Author int    `json:"author"`
	Name   string `json:"name"`
	// Avatar is the old name's picture: the archive's, else the mirror's.
	// No old roles: an archived name draws none (MIGRATION-DISCORD 2.18).
	Avatar     string `json:"avatar,omitempty"`
	Member     string `json:"member"`
	MemberName string `json:"memberName"`
	Linked     int64  `json:"linked,omitempty"` // unix seconds
}

// MoveName is one unclaimed name. Author is -1 for a persona the table has
// not taken in yet, which has no card.
type MoveName struct {
	Author   int    `json:"author"`
	Name     string `json:"name"`
	Messages int    `json:"messages"`
	Avatar   string `json:"avatar,omitempty"`
}

// MoveRename is one persona's names in order. Author and the member are set
// when the table maps the persona to an author, and that author's link is
// drawn.
type MoveRename struct {
	Author     int          `json:"author"`
	Avatar     string       `json:"avatar,omitempty"`
	Names      []MoveNameAt `json:"names"`
	Member     string       `json:"member,omitempty"`
	MemberName string       `json:"memberName,omitempty"`
	Linked     int64        `json:"linked,omitempty"` // unix seconds
}

// MoveNameAt is a name and when this device saw the persona take it (unix
// seconds); zero for the export's name and for a change no device noted.
type MoveNameAt struct {
	Name string `json:"name"`
	At   int64  `json:"at,omitempty"`
}

// originMemo keeps, per message id, an origin check that passed and the
// hash of the bytes it passed on, so a second read checks only new rows. A
// failed check is not kept: it may pass once the policy arrives. The rows
// are read again at each call, and the memo is rebuilt from them, so a
// deleted or expired row drops out and it holds no more than the rooms do.
type originMemo struct {
	mu   sync.Mutex
	byID map[string]originPassed
}

type originPassed struct {
	sum [32]byte
	net string
	pid string
	t   int64
}

// notePersonaRename keeps a rename this device saw (14.2): held is the
// record being replaced.
func (s *Service) notePersonaRename(guildID string, held, signer []byte, p Persona, now time.Time) {
	old, by, err := decodePersona(guildID, held)
	if err != nil || !bytes.Equal(by, signer) || old.Pid != p.Pid || old.Name == p.Name || old.Name == "" || p.Name == "" {
		return
	}
	_ = s.store.NotePersonaRename(guildID, store.PersonaRename{Net: p.Net, PID: p.Pid, Old: old.Name, New: p.Name, At: now.Unix()})
}

// MoveRecord is the section. The owner and members with Manage guild only.
func (s *Service) MoveRecord(guildID string) (MoveRecordView, error) {
	out := MoveRecordView{Channels: []MoveChannel{}, Claims: []MoveClaim{}, UnclaimedTop: []MoveName{}, Renames: []MoveRename{}}
	self := s.id.Fingerprint()
	if !s.IsGuildOwner(guildID, self) && !s.hasPerm(guildID, PermManageGuild) {
		return out, errMoveRecordAdmin
	}
	p := s.bridgePolicy(guildID, "discord")
	if p == nil {
		return out, nil
	}
	out.Mirror, out.Space = true, p.SpaceName
	if p.State == "paused" {
		out.Paused = p.PausedAt
	}
	if p.State == "off" {
		out.Ended = p.OffAt
	}
	idx := map[string]int{}
	for _, r := range p.Rooms {
		if r.Since > 0 && (out.Started == 0 || r.Since < out.Started) {
			out.Started = r.Since
		}
		if !s.canSeeChannel(guildID, r.Channel, self) {
			continue
		}
		idx[r.Channel] = len(out.Channels)
		out.Channels = append(out.Channels, MoveChannel{Channel: r.Channel, Ended: r.Mode == "ended"})
	}

	// The archive's share (the import is half of the move): each page's
	// count, under the channel here its channel was put in front of. A
	// channel the archive fills that the mirror does not is a row too.
	if m, _, ok := s.guildChronicle(guildID); ok {
		mapped := map[string]string{}
		for _, c := range m.Channels {
			if c.Mapped != "" {
				mapped[c.ID] = c.Mapped
			}
		}
		for _, ck := range m.Chunks {
			ch := mapped[ck.Channel]
			if ch == "" || ck.Count <= 0 {
				continue
			}
			i, ok := idx[ch]
			if !ok {
				if !s.guildHasChannel(guildID, ch) || !s.canSeeChannel(guildID, ch, self) {
					continue
				}
				i = len(out.Channels)
				idx[ch] = i
				out.Channels = append(out.Channels, MoveChannel{Channel: ch})
			}
			c := &out.Channels[i]
			c.Archived += ck.Count
			if a := ck.FirstNano / 1e6; a > 0 && (c.First == 0 || a < c.First) {
				c.First = a
			}
			if b := ck.LastNano / 1e6; b > c.Last {
				c.Last = b
			}
		}
	}

	// The rooms the viewer sees and their threads.
	var chans []string
	s.mu.RLock()
	for ch, g := range s.channelToGuild {
		if g != guildID {
			continue
		}
		if r := roomOf(p, ch); r != nil {
			if _, ok := idx[r.Channel]; ok {
				chans = append(chans, ch)
			}
		}
	}
	s.mu.RUnlock()
	// A thread may be closed where its room is open.
	seeable := chans[:0]
	for _, ch := range chans {
		if s.canSeeChannel(guildID, ch, self) {
			seeable = append(seeable, ch)
		}
	}
	chans = seeable
	sort.Strings(chans)

	// Honoured mirrored rows, by the rule rows are drawn by (MirrorViews):
	// counted per room and per persona.
	perPid := map[string]int{}
	expelled := map[string]bool{}
	isExpelled := func(key []byte) bool {
		k := string(key)
		if v, ok := expelled[k]; ok {
			return v
		}
		v := s.bridgeExpelled(guildID, key)
		expelled[k] = v
		return v
	}
	var rows []store.OriginRow
	if err := s.store.OriginRows(chans, func(r store.OriginRow) { rows = append(rows, r) }); err != nil {
		return out, err
	}
	memo := &s.moveMemo
	memo.mu.Lock()
	prev := memo.byID
	memo.mu.Unlock()
	next := make(map[string]originPassed, len(rows))
	now := time.Now()
	for _, r := range rows {
		sum := originRowSum(r)
		got, ok := prev[r.ID]
		if !ok || got.sum != sum {
			m := domain.Message{ID: r.ID, ChannelID: r.ChannelID, Sender: r.Sender, Sent: time.Unix(0, r.Sent).UTC()}
			o, err := checkOrigin(m, r.Origin, now)
			if err != nil {
				continue
			}
			got = originPassed{sum: sum, net: o.Net, pid: o.Pid, t: o.T}
		}
		next[r.ID] = got
		o := Origin{Net: got.net, Pid: got.pid, T: got.t}
		room := roomOf(p, r.ChannelID)
		if o.Net != p.Net || room == nil || !originInForce(p, r.Sender, room, o) || isExpelled(r.Sender) {
			continue
		}
		i, ok := idx[room.Channel]
		if !ok {
			continue
		}
		c := &out.Channels[i]
		c.Messages++
		if c.First == 0 || o.T < c.First {
			c.First = o.T
		}
		if o.T > c.Last {
			c.Last = o.T
		}
		perPid[o.Pid]++
	}
	memo.mu.Lock()
	memo.byID = next
	memo.mu.Unlock()
	out.perPid = perPid

	// The personas as the bridge in force signed them: current name, bot.
	type per struct {
		name   string
		bot    bool
		avatar string
	}
	personas := map[string]per{}
	if prs, err := s.store.BridgePersonas(guildID, 0); err == nil {
		for _, r := range prs {
			if r.Net != p.Net || !bytes.Equal(r.Signer, p.Bridge) {
				continue
			}
			if pp, by, err := decodePersona(guildID, r.Raw); err == nil && bytes.Equal(by, p.Bridge) && pp.Pid == r.PID {
				personas[pp.Pid] = per{name: pp.Name, bot: pp.Bot, avatar: pp.Avatar}
			}
		}
	}

	// Who is who: the table's authors and the links the rows draw.
	v := s.guildLinkView(guildID)
	var authors []chronicleAuthor
	if _, _, ok := s.linkChronicle(guildID); ok && v.HasTable {
		authors = v.Authors
	}
	drawn := map[int]resolvedLink{}
	for ix, l := range v.Links {
		if ix >= 0 && ix < len(authors) && s.linkDrawn(guildID, v, l) {
			drawn[ix] = l
		}
	}
	names := map[string]string{}
	nameOf := func(fpr string) string {
		if nm, ok := names[fpr]; ok {
			return nm
		}
		nm := s.ProfileOf(fpr).Name
		if nick := s.NickOf(guildID, fpr); nick != "" {
			nm = nick
		}
		if fpr == self {
			nm = s.selfStoredProfile().Name
		}
		names[fpr] = nm
		return nm
	}
	// Pictures: the archive's portrait of an author, else the mirror's of
	// the persona the table maps to it, within moveRecordPictures.
	// A picture sent once is charged once.
	budget := moveRecordPictures
	charged := map[string]bool{}
	picture := func(uri string) string {
		if uri == "" || charged[uri] {
			return uri
		}
		if len(uri) > budget {
			return ""
		}
		budget -= len(uri)
		charged[uri] = true
		return uri
	}
	pidsOfAuthor := pidsByAuthor(v.Personas)
	for _, ps := range pidsOfAuthor {
		sort.Strings(ps)
	}
	authorPicture := func(ix int) string {
		if ix >= 0 && ix < len(authors) && authors[ix].Avatar != "" {
			return picture(authors[ix].Avatar)
		}
		for _, pid := range pidsOfAuthor[ix] {
			if pr, ok := personas[pid]; ok && pr.avatar != "" {
				return picture(pr.avatar)
			}
		}
		return ""
	}
	for ix, l := range drawn {
		out.Claims = append(out.Claims, MoveClaim{Author: ix, Name: authors[ix].Name, Member: l.KeyFpr,
			MemberName: nameOf(l.KeyFpr), Linked: l.Evidence.Confirmed})
	}
	sort.Slice(out.Claims, func(i, j int) bool {
		a, b := out.Claims[i], out.Claims[j]
		if a.Linked != b.Linked {
			return a.Linked < b.Linked
		}
		return a.Author < b.Author
	})
	for i := range out.Claims {
		out.Claims[i].Avatar = authorPicture(out.Claims[i].Author)
	}

	// The author each persona is drawn as, by the table (15.2).
	authorOf := func(pid string) int {
		if len(authors) == 0 {
			return -1
		}
		if ix, ok := v.Personas[pid]; ok && ix >= 0 && ix < len(authors) {
			return ix
		}
		return -1
	}
	pidsOf := map[int][]string{}
	for pid := range personas {
		if ix := authorOf(pid); ix >= 0 {
			pidsOf[ix] = append(pidsOf[ix], pid)
		}
	}
	botAuthor := func(ix int) bool {
		if _, kind, _, _ := v.stateOf(ix, v.pid(ix)); kind == custodyKindBot {
			return true
		}
		for _, pid := range pidsOf[ix] {
			if personas[pid].bot {
				return true
			}
		}
		return false
	}

	// Unclaimed: the table's names the rows do not draw as a member, and
	// the personas with honoured rows the table has not taken in.
	var un []MoveName
	byAuthor := map[int]int{}
	for pid, n := range perPid {
		if ix := authorOf(pid); ix >= 0 {
			byAuthor[ix] += n
		} else if pr, ok := personas[pid]; ok && !pr.bot && pr.name != "" {
			un = append(un, MoveName{Author: -1, Name: pr.name, Messages: n, Avatar: pr.avatar})
		}
	}
	for ix, a := range authors {
		if _, ok := drawn[ix]; ok || a.Name == "" || botAuthor(ix) {
			continue
		}
		un = append(un, MoveName{Author: ix, Name: a.Name, Messages: byAuthor[ix]})
	}
	sort.SliceStable(un, func(i, j int) bool {
		if un[i].Messages != un[j].Messages {
			return un[i].Messages > un[j].Messages
		}
		if un[i].Name != un[j].Name {
			return un[i].Name < un[j].Name
		}
		return un[i].Author < un[j].Author
	})
	out.Unclaimed = len(un)
	if len(un) > moveRecordTop {
		un = un[:moveRecordTop]
	}
	for i := range un {
		if un[i].Author >= 0 {
			un[i].Avatar = authorPicture(un[i].Author)
		} else {
			un[i].Avatar = picture(un[i].Avatar)
		}
	}
	out.UnclaimedTop = append(out.UnclaimedTop, un...)

	// Name changes: the export's name, then each rename this device saw.
	notes, _ := s.store.PersonaRenames(guildID)
	byPid := map[string][]MoveNameAt{}
	var order []string
	for _, n := range notes {
		if n.Net != p.Net {
			continue
		}
		// Only personas the bridge in force holds: its bot flag is known.
		if pr, ok := personas[n.PID]; !ok || pr.bot {
			continue
		}
		seq, ok := byPid[n.PID]
		if !ok {
			order = append(order, n.PID)
			seq = []MoveNameAt{{Name: n.Old}}
		} else if seq[len(seq)-1].Name != n.Old {
			seq = append(seq, MoveNameAt{Name: n.Old})
		}
		byPid[n.PID] = append(seq, MoveNameAt{Name: n.New, At: n.At})
	}
	for pid, pr := range personas {
		if _, ok := byPid[pid]; ok || pr.bot || authorOf(pid) < 0 {
			continue
		}
		order = append(order, pid)
		byPid[pid] = []MoveNameAt{{Name: pr.name}}
	}
	for _, pid := range order {
		seq := byPid[pid]
		ix := authorOf(pid)
		if ix >= 0 {
			if botAuthor(ix) {
				continue
			}
			if exp := authors[ix].Name; exp != "" && exp != seq[0].Name {
				seq = append([]MoveNameAt{{Name: exp}}, seq...)
			}
		}
		if pr, ok := personas[pid]; ok && pr.name != "" && pr.name != seq[len(seq)-1].Name {
			seq = append(seq, MoveNameAt{Name: pr.name})
		}
		if len(seq) < 2 {
			continue
		}
		if len(seq) > 32 {
			seq = append(seq[:1:1], seq[len(seq)-31:]...)
		}
		rn := MoveRename{Author: ix, Names: seq}
		// The same picture the name's other rows draw: the author's first.
		if ix >= 0 {
			rn.Avatar = authorPicture(ix)
		}
		if pr, ok := personas[pid]; ok && rn.Avatar == "" && pr.avatar != "" {
			rn.Avatar = picture(pr.avatar)
		}
		if l, ok := drawn[ix]; ok && ix >= 0 {
			rn.Member, rn.MemberName, rn.Linked = l.KeyFpr, nameOf(l.KeyFpr), l.Evidence.Confirmed
		}
		out.Renames = append(out.Renames, rn)
	}
	last := func(r MoveRename) int64 {
		var t int64
		for _, n := range r.Names {
			t = max(t, n.At)
		}
		return t
	}
	sort.SliceStable(out.Renames, func(i, j int) bool {
		a, b := last(out.Renames[i]), last(out.Renames[j])
		if a != b {
			return a > b
		}
		return out.Renames[i].Names[0].Name < out.Renames[j].Names[0].Name
	})
	return out, nil
}

// originRowSum binds a passed check to everything checkOrigin read: the
// row's channel, sender and time and the origin's bytes, each length-
// prefixed.
func originRowSum(r store.OriginRow) [32]byte {
	h := sha256.New()
	var n [8]byte
	for _, f := range [][]byte{[]byte(r.ID), []byte(r.ChannelID), r.Sender, r.Origin} {
		binary.BigEndian.PutUint64(n[:], uint64(len(f)))
		h.Write(n[:])
		h.Write(f)
	}
	binary.BigEndian.PutUint64(n[:], uint64(r.Sent))
	h.Write(n[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}
