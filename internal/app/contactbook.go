package app

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// The contact book: this account's contact links, the requests that came in
// on them, the aliases it gives people, and (this device only) the requests
// it has sent. Links, requests and aliases travel to and from this account's
// own devices only, on the hello stream (contactsync.go); every merge is
// monotone, so no order of arrival can bring a revoked link back or turn an
// accepted request into a pending one (docs/CONTACT-LINKS.md).

const contactBookKey = "contact.book"

// Request states, in the only order a request moves through them.
const (
	contactPending    = 0
	contactSuperseded = 1 // the same person sent a newer request
	contactDropped    = 2 // over a limit, from a blocked account, or expired
	contactDeclined   = 3
	contactAccepted   = 4
)

const (
	contactMaxLinks       = 16
	contactOnceLife       = 7 * 24 * time.Hour
	contactOncePending    = 5
	contactLinkPending    = 50
	contactLinkHourly     = 30
	contactTrayMax        = 200
	contactDeclineMemory  = 30 * 24 * time.Hour
	contactRequestMaxAge  = 14 * 24 * time.Hour
	contactSkew           = 10 * time.Minute
	contactKeepDone       = 30 * 24 * time.Hour
	contactOutMax         = 20
	contactOutEvery       = 24 * time.Hour
	contactRedeposit      = 6 * time.Hour
	contactMaxName        = 64
	contactMaxNote        = 280
	contactMaxLabel       = 48
	contactMaxAlias       = 48
	contactMaxAliases     = 2000
	contactQuietAfter     = 24 * time.Hour
	contactReplyRetryLife = 14 * 24 * time.Hour
)

// The drain cadence: a live link's box every contactSweepEvery, hourly once
// it has been quiet a day, checked every contactSweepTick. Variables only so
// that the e2e build (contacthost_e2e.go) can run them in seconds.
var (
	contactSweepEvery = 10 * time.Minute
	contactSweepQuiet = time.Hour
	contactSweepTick  = time.Minute
)

type contactLinkRec struct {
	ID      string   `json:"id"` // hex link id
	Once    bool     `json:"once,omitempty"`
	Label   string   `json:"label,omitempty"`
	LabelAt int64    `json:"labelAt,omitempty"`
	Created int64    `json:"created"`
	Expires int64    `json:"expires,omitempty"`
	Nodes   []string `json:"nodes"`
	Hint    string   `json:"hint,omitempty"`
	Code    string   `json:"code"`
	Revoked bool     `json:"revoked,omitempty"`
	Spent   string   `json:"spent,omitempty"`
	Dropped int      `json:"dropped,omitempty"`
	LastReq int64    `json:"lastReq,omitempty"`
	At      int64    `json:"at"`
}

func (l *contactLinkRec) live(now time.Time) bool {
	return !l.Revoked && l.Spent == "" && (l.Expires == 0 || now.UnixMilli() < l.Expires)
}

type contactReqRec struct {
	Nonce      string   `json:"nonce"` // hex
	Link       string   `json:"link"`
	From       string   `json:"from"`
	FromKey    []byte   `json:"fromKey"`
	Name       string   `json:"name,omitempty"`
	Note       string   `json:"note,omitempty"`
	Sent       int64    `json:"sent"`
	Arrived    int64    `json:"arrived"`
	Taken      int64    `json:"taken,omitempty"` // when this device took this one in
	ReplyTag   []byte   `json:"replyTag"`
	ReplyKey   []byte   `json:"replyKey"`
	ReplyNodes []string `json:"replyNodes"`
	State      int      `json:"state"`
	DM         string   `json:"dm,omitempty"`
	At         int64    `json:"at"`
}

type contactAliasRec struct {
	Alias string `json:"alias"`
	Set   int64  `json:"set"`
	At    int64  `json:"at"`
}

// contactOut is a request this device sent and is waiting on.
type contactOut struct {
	Nonce      string   `json:"nonce"`
	Owner      string   `json:"owner"` // fingerprint
	OwnerKey   []byte   `json:"ownerKey"`
	Hint       string   `json:"hint,omitempty"`
	Tag        []byte   `json:"tag"`
	Seal       []byte   `json:"seal"`
	Nodes      []string `json:"nodes"`
	ReplyNodes []string `json:"replyNodes"`
	Signed     []byte   `json:"signed"` // the payload sealed on each deposit
	Sent       int64    `json:"sent"`
	Deposited  int64    `json:"deposited,omitempty"`
	DM         string   `json:"dm,omitempty"`
	Code       string   `json:"code,omitempty"`
	Joined     bool     `json:"joined,omitempty"`
	// Redeemed is the DM this device set out to join for the answer, written
	// before the join: a retry after a crash or an unreadable roster still
	// knows the membership is this request's to undo.
	Redeemed string `json:"redeemed,omitempty"`
}

type contactBook struct {
	Links   map[string]*contactLinkRec  `json:"links,omitempty"`
	Reqs    map[string]*contactReqRec   `json:"reqs,omitempty"`
	Aliases map[string]*contactAliasRec `json:"aliases,omitempty"`
	Seen    map[string]int64            `json:"seen,omitempty"` // nonce -> first seen
	Out     map[string]*contactOut      `json:"out,omitempty"`
	Stamp   int64                       `json:"stamp,omitempty"`

	// Not persisted.
	hourly map[string][]int64 // link -> arrival times in the last hour
	cursor map[peer.ID]int64  // own device -> how far its changes have reached us
	pushed map[peer.ID]int64  // own device -> how far we have pushed to it
}

func newContactBook() *contactBook {
	return &contactBook{
		Links:   map[string]*contactLinkRec{},
		Reqs:    map[string]*contactReqRec{},
		Aliases: map[string]*contactAliasRec{},
		Seen:    map[string]int64{},
		Out:     map[string]*contactOut{},
		hourly:  map[string][]int64{},
		cursor:  map[peer.ID]int64{},
		pushed:  map[peer.ID]int64{},
	}
}

// stamp is the change stamp of a record changed now: never below the last
// one, so a page cursor never skips a change.
func (b *contactBook) stamp() int64 {
	now := time.Now().UnixMilli()
	if now <= b.Stamp {
		now = b.Stamp + 1
	}
	b.Stamp = now
	return now
}

func (s *Service) loadContactBook() {
	b := newContactBook()
	if raw, err := s.store.GetSetting(contactBookKey); err == nil && raw != "" {
		var disk contactBook
		if json.Unmarshal([]byte(raw), &disk) == nil {
			for k, v := range disk.Links {
				b.Links[k] = v
			}
			for k, v := range disk.Reqs {
				b.Reqs[k] = v
			}
			for k, v := range disk.Aliases {
				b.Aliases[k] = v
			}
			for k, v := range disk.Seen {
				b.Seen[k] = v
			}
			for k, v := range disk.Out {
				b.Out[k] = v
			}
			b.Stamp = disk.Stamp
		}
	}
	s.contactMu.Lock()
	s.contacts = b
	s.gcContactsLocked(time.Now())
	s.contactMu.Unlock()
}

// persistContactsLocked writes the book. contactMu is held.
func (s *Service) persistContactsLocked() {
	if raw, err := json.Marshal(s.contacts); err == nil {
		_ = s.store.SetSetting(contactBookKey, string(raw))
	}
}

// gcContactsLocked forgets what no rule needs any more: requests a month past
// pending, pending ones a month old, nonces past the replay window, and sent
// requests past their retry life. contactMu is held.
func (s *Service) gcContactsLocked(now time.Time) {
	b := s.contacts
	cut := now.Add(-contactKeepDone).UnixMilli()
	for n, r := range b.Reqs {
		if r.At < cut {
			delete(b.Reqs, n)
		}
	}
	seenCut := now.Add(-contactRequestMaxAge - 2*contactSkew).UnixMilli()
	for n, at := range b.Seen {
		if at < seenCut {
			if _, kept := b.Reqs[n]; !kept {
				delete(b.Seen, n)
			}
		}
	}
	outCut := now.Add(-contactReplyRetryLife).UnixMilli()
	for n, o := range b.Out {
		if o.Sent < outCut {
			delete(b.Out, n)
		}
	}
	for id, l := range b.Links {
		if (l.Revoked || l.Spent != "" || (l.Expires != 0 && l.Expires < now.UnixMilli())) && l.At < cut {
			delete(b.Links, id)
		}
	}
}

// mergeContactLink folds a link record from an own device into ours. Revoked
// and spent are sticky; the label is newest-wins; counters take the larger.
// Reports whether ours changed.
func mergeContactLink(mine *contactLinkRec, in contactLinkRec) bool {
	changed := false
	if in.Revoked && !mine.Revoked {
		mine.Revoked, changed = true, true
	}
	if in.Spent != "" && mine.Spent == "" {
		mine.Spent, changed = in.Spent, true
	}
	if in.LabelAt > mine.LabelAt {
		mine.Label, mine.LabelAt, changed = in.Label, in.LabelAt, true
	}
	if in.Dropped > mine.Dropped {
		mine.Dropped, changed = in.Dropped, true
	}
	if in.LastReq > mine.LastReq {
		mine.LastReq, changed = in.LastReq, true
	}
	return changed
}

// mergeContactReq folds a request record from an own device into ours. The
// state only moves forward; of two accepts, the lower DM id wins. Reports
// whether ours changed, and the DM ours named before, when the winner differs.
func mergeContactReq(mine *contactReqRec, in contactReqRec) (changed bool, lostDM string) {
	if in.State > mine.State {
		if mine.State == contactAccepted {
			return false, ""
		}
		mine.State, mine.DM, changed = in.State, in.DM, true
		return changed, ""
	}
	if in.State == contactAccepted && mine.State == contactAccepted && in.DM != "" && in.DM != mine.DM {
		if mine.DM == "" || in.DM < mine.DM {
			lostDM = mine.DM
			mine.DM, changed = in.DM, true
		}
	}
	return changed, lostDM
}

// contactLinkView is a link as the front end shows it.
type ContactLinkView struct {
	ID      string `json:"id"`
	Once    bool   `json:"once"`
	Label   string `json:"label"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires,omitempty"`
	Code    string `json:"code"`
	URL     string `json:"url"`
	Live    bool   `json:"live"`
	Revoked bool   `json:"revoked"`
	Spent   bool   `json:"spent"`
	Pending int    `json:"pending"`
	Dropped int    `json:"dropped"`
}

// ContactRequestView is a request in the tray.
type ContactRequestView struct {
	Nonce   string `json:"nonce"`
	From    string `json:"from"`
	Name    string `json:"name"`
	Note    string `json:"note,omitempty"`
	Link    string `json:"link"`
	Label   string `json:"label"`
	Arrived int64  `json:"arrived"`
	// NameClash: the name they gave themselves is one already used by a
	// contact or an alias of someone else.
	NameClash bool `json:"nameClash,omitempty"`
}

// ContactLinks lists this account's contact links, newest first, the ones
// past use included until they are forgotten.
func (s *Service) ContactLinks() []ContactLinkView {
	now := time.Now()
	s.contactMu.Lock()
	defer s.contactMu.Unlock()
	pending := map[string]int{}
	for _, r := range s.contacts.Reqs {
		if r.State == contactPending {
			pending[r.Link]++
		}
	}
	out := make([]ContactLinkView, 0, len(s.contacts.Links))
	for _, l := range s.contacts.Links {
		out = append(out, ContactLinkView{
			ID: l.ID, Once: l.Once, Label: l.Label, Created: l.Created, Expires: l.Expires,
			Code: l.Code, URL: contactLinkURL(l.Code), Live: l.live(now), Revoked: l.Revoked,
			Spent: l.Spent != "", Pending: pending[l.ID], Dropped: l.Dropped,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created > out[j].Created
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ContactRequests lists the pending requests, newest first.
func (s *Service) ContactRequests() []ContactRequestView {
	names := map[string]string{} // lowercased name -> fingerprint that holds it
	for f, a := range s.ContactAliases() {
		names[lowerName(a)] = f
	}
	s.contactMu.Lock()
	var out []ContactRequestView
	for _, r := range s.contacts.Reqs {
		if r.State != contactPending {
			continue
		}
		label := ""
		if l := s.contacts.Links[r.Link]; l != nil {
			label = l.Label
		}
		out = append(out, ContactRequestView{
			Nonce: r.Nonce, From: r.From, Name: r.Name, Note: r.Note,
			Link: r.Link, Label: label, Arrived: r.Arrived,
		})
	}
	s.contactMu.Unlock()
	for i := range out {
		n := lowerName(out[i].Name)
		if n == "" {
			continue
		}
		if f, ok := names[n]; ok && f != out[i].From {
			out[i].NameClash = true
			continue
		}
		if f := s.fingerprintNamed(n); f != "" && f != out[i].From {
			out[i].NameClash = true
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Arrived != out[j].Arrived {
			return out[i].Arrived > out[j].Arrived
		}
		return out[i].Nonce < out[j].Nonce
	})
	return out
}

// ContactAliases is this account's aliases, fingerprint to name.
func (s *Service) ContactAliases() map[string]string {
	s.contactMu.Lock()
	defer s.contactMu.Unlock()
	out := make(map[string]string, len(s.contacts.Aliases))
	for f, a := range s.contacts.Aliases {
		if a.Alias != "" {
			out[f] = a.Alias
		}
	}
	return out
}

func lowerName(n string) string { return strings.ToLower(strings.TrimSpace(n)) }

// fingerprintNamed is the account whose learned profile name is n
// (lowercased), or "".
func (s *Service) fingerprintNamed(n string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for f, p := range s.profiles {
		if lowerName(p.Name) == n {
			return f
		}
	}
	return ""
}
