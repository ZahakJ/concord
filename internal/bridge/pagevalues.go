package bridge

// The page's storage, moved behind the bridge (docs/PERSONAL-INVITES.md 12.5,
// stage S1). Drafts, failed sends and settings are read from and written to
// the account's sealed store, and only an unlocked session can reach them.
// The one thing of an account's left in the browser's storage is the web
// build's per-start API key, which the page needs to reach the core at all.

import (
	"errors"
	"regexp"
	"strings"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/store"
)

// CodePageValue: a page value out of bounds. Detail names it
// ({"key": name}), or names nothing when the batch as a whole is at fault.
const CodePageValue = "page-value-bounds"

// PageValuesChange is one accepted batch, as the account's other open pages
// are told of it. Origin is the id of the page that wrote it, so that page
// can leave its own change alone.
type PageValuesChange struct {
	Origin string            `json:"origin"`
	Set    map[string]string `json:"set"`
	Del    []string          `json:"del"`
}

// PageValues returns every value the page keeps for the unlocked account.
func (b *Bridge) PageValues() (map[string]string, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.PageValues()
}

// WritePageValues sets and deletes page values in one batch, and tells the
// account's other open pages what changed. origin is the writing page's id.
func (b *Bridge) WritePageValues(set map[string]string, del []string, origin string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	if err := svc.WritePageValues(set, del); err != nil {
		var pe *store.PageValueError
		if errors.As(err, &pe) {
			return &CodedError{Code: CodePageValue, Msg: err.Error(), Detail: map[string]string{"key": pe.Key}}
		}
		return err
	}
	if fn := b.OnPageValues; fn != nil && (len(set) > 0 || len(del) > 0) {
		if len(origin) > maxClientIDLen {
			origin = ""
		}
		if set == nil {
			set = map[string]string{}
		}
		if del == nil {
			del = []string{}
		}
		fn(PageValuesChange{Origin: origin, Set: set, Del: del})
	}
	return nil
}

// SendClaim: the page sending a waiting message, when it last said so (Unix
// ms), and how long that holds from now (ms). Pages go by Left: their clocks
// need not agree with this one.
type SendClaim struct {
	Tab  string `json:"tab"`
	At   int64  `json:"at"`
	Left int64  `json:"left"`
}

// Bounds on the send claims: a claim lapses after sendClaimTTL (the page
// renews it while it sends), and the table and one call are capped. A page
// whose event stream is up gets sendClaimAttachedTTL: a browser holds a hidden
// page's timers back to one a minute, too slow to renew in the shorter time.
// It is a bound all the same. A stream over a line that went dead can look up
// for many minutes, and a page may have failed to let a claim go.
const (
	sendClaimTTL         = 45 * time.Second
	sendClaimAttachedTTL = 3 * time.Minute

	maxSendClaims      = 4096
	maxSendClaimID     = 128
	maxSendClaimsBatch = 256
)

// ClaimSends is the one place the account's open pages agree on who sends a
// message waiting in an outbox they share (lib/outbox.svelte.js). Under one
// lock it releases the ids in release that tab holds (all it holds, with
// all), claims the ids in claim that no other tab holds, and returns the
// whole table: a page reads its grants there. A claim that lapsed is nobody's
// and is never returned.
func (b *Bridge) ClaimSends(tab string, claim, release []string, all bool) (map[string]SendClaim, error) {
	if _, err := b.service(); err != nil {
		return nil, err
	}
	if tab == "" || len(tab) > maxClientIDLen || len(claim) > maxSendClaimsBatch || len(release) > maxSendClaimsBatch {
		return nil, errors.New("bridge: bad send claim")
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sendClaims == nil {
		b.sendClaims = map[string]SendClaim{}
	}
	left := func(c SendClaim) time.Duration {
		ttl := sendClaimTTL
		if b.clientStreams[c.Tab] > 0 {
			ttl = sendClaimAttachedTTL
		}
		return ttl - now.Sub(time.UnixMilli(c.At))
	}
	for id, c := range b.sendClaims {
		if left(c) <= 0 {
			delete(b.sendClaims, id)
		}
	}
	for id, c := range b.sendClaims {
		if all && c.Tab == tab {
			delete(b.sendClaims, id)
		}
	}
	for _, id := range release {
		if c, ok := b.sendClaims[id]; ok && c.Tab == tab {
			delete(b.sendClaims, id)
		}
	}
	for _, id := range claim {
		if id == "" || len(id) > maxSendClaimID {
			continue
		}
		c, held := b.sendClaims[id]
		if held && c.Tab != tab {
			continue
		}
		if !held && len(b.sendClaims) >= maxSendClaims {
			continue
		}
		b.sendClaims[id] = SendClaim{Tab: tab, At: now.UnixMilli()}
	}
	out := make(map[string]SendClaim, len(b.sendClaims))
	for id, c := range b.sendClaims {
		c.Left = left(c).Milliseconds()
		out[id] = c
	}
	return out, nil
}

// PageKey returns the key the page seals its IndexedDB records under.
func (b *Bridge) PageKey() ([]byte, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.PageKey()
}

// linkCodeTTL: how long a held device-link code waits for the login screen.
var linkCodeTTL = 10 * time.Minute

// HoldLinkCode keeps a device-link code that arrived by deep link before the
// login screen could take it (lib/deeplink.js). It lives in this process's
// memory only, never in the page's storage, never on disk, and for
// linkCodeTTL at most. An empty code clears it.
func (b *Bridge) HoldLinkCode(code string) {
	if len(code) > 4096 {
		return
	}
	b.mu.Lock()
	b.heldLinkCode = code
	b.heldLinkAt = time.Now()
	b.mu.Unlock()
}

// TakeLinkCode hands the held device-link code over once, and forgets it.
// One held longer than linkCodeTTL is forgotten unread.
func (b *Bridge) TakeLinkCode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.heldLinkCode
	if time.Since(b.heldLinkAt) > linkCodeTTL {
		c = ""
	}
	b.heldLinkCode = ""
	return c
}

// HoldJoinCode keeps the invite from a concord://join link the OS opened
// (PERSONAL-INVITES 4.3), for the page to take once: a personal invite, or a
// guild invite (CI1). Memory only, for joinCodeTTL at most. Only what the
// landing page itself accepts is held, CP1 and 40 to 2045 base64url
// characters, or a CI1 code that decodes whole; anything else is dropped.
// Reports whether the code was kept. The page only fills in the Join dialog
// with it: joining takes the person's press.
func (b *Bridge) HoldJoinCode(link string) bool {
	// A contact link (docs/CONTACT-LINKS.md) has a slot of its own.
	if t := strings.TrimSpace(link); len(t) > len(contactLinkPrefix) && strings.EqualFold(t[:len(contactLinkPrefix)], contactLinkPrefix) {
		return b.holdContactCode(t[len(contactLinkPrefix):])
	}
	code := appsvc.PersonalCodeIn(link)
	if !wellFormedPersonalCode(code) {
		// A guild invite (CI1) rides the same link; only one that decodes
		// whole is held.
		if code = appsvc.GuildCodeIn(link); code == "" {
			return false
		}
	}
	b.mu.Lock()
	b.heldJoinCode, b.heldJoinAt = code, time.Now()
	fn := b.OnJoinLink
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
	return true
}

// wellFormedPersonalCode is the landing page's own pattern for a personal
// code: CP1 and 40 to 2045 base64url characters. (Go's regexp caps a repeat
// count at 1000, so the length is checked apart.)
func wellFormedPersonalCode(c string) bool {
	n := len(c) - 3
	return n >= 40 && n <= 2045 && personalCodeRe.MatchString(c)
}

var personalCodeRe = regexp.MustCompile(`^CP1[A-Za-z0-9_-]+$`)

// joinCodeTTL: how long an invite the OS opened waits for the person. A
// newcomer installs Concord, comes back to the invite page, taps the link
// and may make the account much later; ten minutes lost it (walkthrough
// 0.69.38).
var joinCodeTTL = 24 * time.Hour

// TakeJoinCode hands the held invite over, and forgets it once an account is
// open. Before that (the first-run or unlock screen) it stays held, so a page
// that reloads mid-setup still has it; the page takes it again after sign-in
// (Login.svelte), which is the take that forgets.
func (b *Bridge) TakeJoinCode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.heldJoinCode
	if time.Since(b.heldJoinAt) > joinCodeTTL {
		c = ""
		b.heldJoinCode = ""
	}
	if b.svc != nil {
		b.heldJoinCode = ""
	}
	return c
}

const contactLinkPrefix = "concord://contact?c="

// holdContactCode keeps a contact link (concord://contact?c=CC1…) the OS
// opened, in a slot of its own so it never replaces a personal invite that
// waits, for the page to take once. Memory only, for joinCodeTTL at most, and
// only a well-formed CC1 code of bounded length.
func (b *Bridge) holdContactCode(code string) bool {
	if !wellFormedContactCode(code) {
		return false
	}
	b.mu.Lock()
	b.heldContactCode, b.heldContactAt = code, time.Now()
	fn := b.OnJoinLink
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
	return true
}

// wellFormedContactCode: CC1 and 60 to 1197 base64url characters.
func wellFormedContactCode(c string) bool {
	n := len(c) - 3
	return n >= 60 && n <= 1197 && contactCodeRe.MatchString(c)
}

var contactCodeRe = regexp.MustCompile(`^CC1[A-Za-z0-9_-]+$`)

// TakeContactCode hands the held contact link over once, and forgets it.
func (b *Bridge) TakeContactCode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.heldContactCode
	if time.Since(b.heldContactAt) > joinCodeTTL {
		c = ""
	}
	b.heldContactCode = ""
	return c
}
