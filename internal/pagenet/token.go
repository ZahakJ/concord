package pagenet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/pagestore"
	"github.com/ZahakJ/concord/internal/pagestore/blindrsa"
)

// The token's way from a code to an allocation (§3.3; §10, slice 2b as
// built, item 10; slice 3, and the 3a fix round):
//
//  1. StartToken takes the CS2 code, unless it is already past its own
//     expiry, and the store's token key if a contact gave it (checked
//     against the code's key id). It dials nothing. The key's fetch is put
//     at a random time FetchGap to FetchGap+FetchSpread later, so the
//     fetch is not the moment the code was typed, and within the first
//     third of what is left of the code's life (fix check 3a, N7).
//  2. TokenStep, once that time has come, fetches the key in a token
//     session of its own (Client.TokenKey: the code's key id and the clock
//     checked), and closes that session. The issue is put at a random time
//     IssueGap to IssueGap+IssueSpread later (and before the code's
//     expiry), so the fetch and the issue are not one moment at the store.
//  3. TokenStep, once that time has come, draws the spend's delay
//     (SpendFloor to two days, never within five minutes of a period
//     boundary), names the spend's period by the device's clock, and in
//     another token session, with another key, spends the code at
//     `issue`: the store states its clock first, and the device sends the
//     code only if that clock is within TokenSkew of its own. The token
//     and the spend's time are written down before anything else, so a
//     restart keeps both. A store whose clock is not the device's pauses
//     the way: it is not asked again until the person asks (RetryClock),
//     and never more than clockTries times for one code (fix check 3a,
//     N2: each ask is one yes or no about the device's clock, and the code
//     names the person).
//  4. TokenStep, once the spend's time has come, opens a write session and
//     spends the token at `open` under A. On `refused` it tries `renew`
//     at the counter the caller gives (the page may already be open); on
//     `full` or any failure it keeps the token and tries again later, never
//     within five minutes of the period's end; at that point the token is
//     dropped.
//
// Every state has a way out (review 3a, M2). While the code is held the
// state ends at the code's own expiry (ErrCodeExpired); every wait is put
// before it. A code the store refuses at `issue` is asked again after a
// back-off drawn as a spend's retry, and dropped at the issueRefusals'th
// refusal (ErrCodeRefused): a refusal is a spent, expired or mistyped code,
// and also a store out of its day's budget or failing to sign, which pass
// (fix check 3a, N4). A key whose id is not the code's drops the state at
// once (pagestore.ErrWrongKey). A store whose clock is not the device's
// pauses the way (ErrClockPaused) until RetryClock, and ends it at the
// clockTries'th time (ErrClockGaveUp). Any other failure of a fetch or an
// issue (no route) keeps the code and backs off. A spend that the store
// refuses, `open` and `renew` both, spendTries times is dropped
// (ErrTokenRefused). A state file that cannot be read, or whose counters
// are negative, is reported, and CancelToken removes it, as it removes
// any state.
//
// The state is one file per store in the device's directory, 0600, owned
// by the device's user, replaced whole on each change, under one lock
// file for the directory, token.lock, so two processes or two Devices on
// one directory take turns. The lock's name names no store, and it stays
// (unlinking a lock file races with flock).

// Spend delay, issue gap and back-off.
const (
	// SpendDelay is the most the spend waits after the issue (§3.3), and
	// SpendFloor the least: a spend never follows its issue within the
	// hour (review 3a, L4).
	SpendDelay = 48 * time.Hour
	SpendFloor = time.Hour
	// boundaryGuard keeps the spend this far from a period boundary, so a
	// store whose clock is up to TokenSkew off takes the token in the
	// period the device named (slice 2b as built, item 4).
	boundaryGuard = pagestore.TokenSkew
	// FetchGap and FetchSpread: the key is fetched FetchGap plus a random
	// part of FetchSpread after the code was taken.
	FetchGap    = time.Minute
	FetchSpread = time.Hour
	// IssueGap and IssueSpread: the issue comes IssueGap plus a random part
	// of IssueSpread after the key was fetched.
	IssueGap    = 10 * time.Minute
	IssueSpread = 3 * time.Hour
	// RetrySpread is the most a failed spend waits before it is tried
	// again, and the longest back-off of a failed fetch or issue.
	RetrySpread = 6 * time.Hour
	// retryBase is a failed fetch or issue's first back-off; each failure
	// in a row doubles it, up to RetrySpread.
	retryBase = time.Minute
	// issueTries is how many times one step asks `issue`.
	issueTries = 3
	// spendTries is how many spends the store may refuse, `open` and
	// `renew` both, before the token is dropped.
	spendTries = 3
	// issueRefusals is how many times the store may refuse the code at
	// `issue` before it is dropped (fix check 3a, N4).
	issueRefusals = 3
	// clockTries is how many times one code is taken to a store whose
	// clock is not the device's before the way ends (fix check 3a, N2).
	clockTries = 3
)

// lockName is the token lock's file in the device's directory: one for
// every store, so the directory does not name the stores a device ever
// had a Device for (fix check 3a, N3).
const lockName = "token.lock"

// Errors of the token's way.
var (
	ErrNotTokenCode = errors.New("pagenet: not a CS2 code (the store admits by code alone, or the code is mistyped)")
	ErrTokenPending = errors.New("pagenet: a token for this store is already on its way")
	ErrNoToken      = errors.New("pagenet: no token on its way for this store")
	ErrTokenLapsed  = errors.New("pagenet: the token's period ended before it was spent; it is dropped")
	ErrPageRemoved  = errors.New("pagenet: the store removed this allocation")
	ErrCodeExpired  = errors.New("pagenet: the code is past its expiry; it is dropped")
	ErrCodeRefused  = errors.New("pagenet: the store refused the code at each of three asks; it is dropped")
	// ErrClockPaused is the token's way paused because the store's clock
	// and this device's differ: nothing is asked until RetryClock. It is a
	// state the screen shows, not news: the step that found the clocks
	// apart said pagestore.ErrStoreClock, once.
	ErrClockPaused = errors.New("pagenet: this device's clock and the store's differ; the token waits until you try again")
	// ErrClockGaveUp ends the way: the store's clock was not the device's
	// at clockTries asks. The code is not spent and may be given again.
	ErrClockGaveUp  = errors.New("pagenet: this device's clock and the store's differed three times; the code is put aside, unspent")
	ErrTokenRefused = errors.New("pagenet: the store refused the token again and again; it is dropped")
	ErrTokenBusy    = errors.New("pagenet: another process is on this store's token way")
	// ErrStateDamaged and ErrStateNotOwned are a state file that cannot be
	// taken: CancelToken removes it.
	ErrStateDamaged  = errors.New("pagenet: the token state file is damaged; CancelToken removes it")
	ErrStateNotOwned = errors.New("pagenet: the token state file is not the device's alone; CancelToken removes it")
)

// tokenState is what the device keeps between the steps. Code is held
// until it is spent at `issue`, with its own expiry (CodeExp); Key from
// its fetch, Token from the issue until it is spent at `open`. RetryAt and
// Fails are a failed fetch or issue's back-off; CodeRefused counts
// refusals at `issue`, ClockAsks the asks a store's clock failed, and
// ClockPaused holds the way until RetryClock; Refused counts spends the
// store refused. A negative counter is a damaged file.
type tokenState struct {
	Store   string `json:"store"`
	Code    string `json:"code,omitempty"`
	CodeExp int64  `json:"code_exp,omitempty"`
	Key     []byte `json:"key,omitempty"`
	FetchAt int64  `json:"fetch_at,omitempty"`
	IssueAt int64  `json:"issue_at,omitempty"`
	RetryAt int64  `json:"retry_at,omitempty"`
	Fails   int    `json:"fails,omitempty"`
	// CodeRefused, ClockAsks and ClockPaused: fix check 3a, N4 and N2.
	CodeRefused int    `json:"code_refused,omitempty"`
	ClockAsks   int    `json:"clock_asks,omitempty"`
	ClockPaused bool   `json:"clock_paused,omitempty"`
	Token       []byte `json:"token,omitempty"`
	// KeyID is the full id of the token key (pagestore.TokenKeyID), kept
	// from the issue with the token until it is spent (slice 4b): the
	// token does not carry it, and the app compares it with its contacts'
	// before every step (TokenKeyID).
	KeyID   []byte `json:"key_id,omitempty"`
	Period  uint32 `json:"period,omitempty"`
	SpendAt int64  `json:"spend_at,omitempty"`
	Refused int    `json:"refused,omitempty"`
}

func (d *Device) statePath() string {
	return filepath.Join(d.dir, "token-"+d.path.Store.String()+".json")
}

// tempPrefix names this store's temporary state files, so a sweep takes
// only its own.
func (d *Device) tempPrefix() string { return ".token-" + d.path.Store.String() + "-" }

// loadState reads the state, if there is one. The file is opened once,
// not following a link, and that handle is checked: a regular file, no
// bit for group or others, owned by the device's user (ownedFile).
func (d *Device) loadState() (*tokenState, error) {
	f, err := openState(d.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrStateNotOwned
	}
	defer f.Close()
	if err := ownedFile(f); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil, err
	}
	var st tokenState
	if json.Unmarshal(b, &st) != nil || st.Store != d.path.Store.String() {
		return nil, ErrStateDamaged
	}
	// A counter is never negative: one that is would be a negative shift
	// in the back-off (fix check 3a, N5).
	if st.Fails < 0 || st.Refused < 0 || st.CodeRefused < 0 || st.ClockAsks < 0 {
		return nil, ErrStateDamaged
	}
	return &st, nil
}

// saveState writes st whole: a temporary file, synced, renamed over the
// old one, and the directory synced.
func (d *Device) saveState(st *tokenState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(d.dir, d.tempPrefix()+"*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, d.statePath()); err != nil {
		return err
	}
	return syncDir(d.dir)
}

func (d *Device) dropState() error {
	if err := os.Remove(d.statePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(d.dir)
}

// sweep removes this store's temporary state files: a crash between the
// write and the rename leaves one, holding a code or an unspent token
// (review 3a, L3). Under the lock, so no live write is taken; a lock held
// elsewhere leaves the sweep to that process's next New.
func (d *Device) sweep() error {
	unlock, err := d.lock()
	if errors.Is(err, ErrTokenBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	es, err := os.ReadDir(d.dir)
	if err != nil {
		return err
	}
	for _, e := range es {
		if strings.HasPrefix(e.Name(), d.tempPrefix()) {
			if err := os.Remove(filepath.Join(d.dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return syncDir(d.dir)
}

// lock takes the token lock: d.mu within the process, and the directory's
// lock file, lockName, across processes (and across two Devices on one
// directory, as a lock is per open file). A lock held elsewhere is
// ErrTokenBusy, at once.
func (d *Device) lock() (func(), error) {
	d.mu.Lock()
	f, err := lockFile(filepath.Join(d.dir, lockName))
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	return func() { unlockFile(f); d.mu.Unlock() }, nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// StartToken begins the token's way with a CS2 code. contactKey, when
// not nil, is the store's token key as a contact gave it (blindrsa
// encoding); it is taken only if its id is the one the code names
// (pagestore.ErrWrongKey), and then no key is fetched. A code past its
// own expiry is ErrCodeExpired. Nothing is dialled.
func (d *Device) StartToken(code string, contactKey []byte) error {
	want, ok := pagestore.CodeKeyID(code)
	if !ok {
		return ErrNotTokenCode
	}
	exp, _ := pagestore.CodeExpiry(code)
	now := d.now()
	if now.Unix() >= exp {
		return ErrCodeExpired
	}
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	old, err := d.loadState()
	if err != nil {
		return err
	}
	if old != nil {
		return ErrTokenPending
	}
	st := &tokenState{Store: d.path.Store.String(), Code: code, CodeExp: exp}
	if contactKey != nil {
		pk, err := blindrsa.ParsePublicKey(contactKey)
		if err != nil {
			return err
		}
		if !keyMatches(pk, want) {
			return pagestore.ErrWrongKey
		}
		st.Key = pk.Bytes()
		st.IssueAt = now.Unix()
	} else {
		at, err := fetchTime(now, exp)
		if err != nil {
			return err
		}
		st.FetchAt = at.Unix()
	}
	return d.saveState(st)
}

// fetchTime draws the key's fetch: FetchGap plus a random part of
// FetchSpread after now, held within the first third of what is left
// before codeExp (unix seconds), so the issue and its retries have the
// rest (fix check 3a, N7). With less than three FetchGaps left it is a
// third of the way.
func fetchTime(now time.Time, codeExp int64) (time.Time, error) {
	third := time.Unix(codeExp, 0).Sub(now) / 3
	span := min(FetchSpread, third-FetchGap)
	if span < time.Second {
		return now.Add(max(third, 0)), nil
	}
	gap, err := randDuration(span)
	if err != nil {
		return time.Time{}, err
	}
	return now.Add(FetchGap + gap), nil
}

// issueTime draws the issue: IssueGap plus a random part of IssueSpread
// after the fetch at now, or, if that is past halfway from now to the
// code's end (codeExp, unix seconds), halfway: so the issue is by two
// thirds of the code's life after its fetch, with time left to back off.
func issueTime(now time.Time, codeExp int64) (time.Time, error) {
	gap, err := randDuration(IssueSpread)
	if err != nil {
		return time.Time{}, err
	}
	at := now.Add(IssueGap + gap).Unix()
	if half := now.Unix() + (codeExp-now.Unix())/2; at > half {
		at = half
	}
	return time.Unix(at, 0), nil
}

// RetryClock is the person's "try again" after ErrClockPaused: the next
// step asks the store now. It does nothing when the way is not paused.
// The clockTries'th ask that finds the clocks apart ends the way.
func (d *Device) RetryClock() error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	st, err := d.loadState()
	if err != nil {
		return err
	}
	if st == nil {
		return ErrNoToken
	}
	if !st.ClockPaused {
		return nil
	}
	st.ClockPaused, st.RetryAt = false, 0
	return d.saveState(st)
}

// CancelToken ends the token's way for this store: the state, whatever it
// holds and whether or not it can be read, is removed. A code it held is
// not spent and may be given to StartToken again.
func (d *Device) CancelToken() error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return d.dropState()
}

// TokenKeyID is the full id of the token key this store's way holds
// (slice 4b; SOCIAL §10, "Required before the token switch"): known once
// the key is taken, from the store or from a contact, and kept with the
// token until it is spent. ok is false before the key is taken, and when
// no way is under way. A state that holds a token and no key id (one
// written before 4b) is ErrStateDamaged: the app compares the id with its
// contacts' before every step, and a token it cannot compare is not spent.
func (d *Device) TokenKeyID() (id [32]byte, ok bool, err error) {
	unlock, err := d.lock()
	if err != nil {
		return id, false, err
	}
	defer unlock()
	st, err := d.loadState()
	if err != nil || st == nil {
		return id, false, err
	}
	switch {
	case st.Token != nil && len(st.KeyID) != len(id):
		return id, false, ErrStateDamaged
	case st.Token != nil:
		return [32]byte(st.KeyID), true, nil
	case st.Key != nil:
		pk, err := blindrsa.ParsePublicKey(st.Key)
		if err != nil {
			return id, false, ErrStateDamaged
		}
		return pagestore.TokenKeyID(pk), true, nil
	}
	return id, false, nil
}

// TokenKey is the token key the way holds, in its blind RSA encoding
// (slice 5): what the grant carries to contacts, so one given a code for
// the store passes it to StartToken as contactKey. ok is false before the
// key is taken and when no way is under way.
func (d *Device) TokenKey() (key []byte, ok bool, err error) {
	unlock, err := d.lock()
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	st, err := d.loadState()
	if err != nil || st == nil || st.Key == nil {
		return nil, false, err
	}
	if _, err := blindrsa.ParsePublicKey(st.Key); err != nil {
		return nil, false, ErrStateDamaged
	}
	return bytes.Clone(st.Key), true, nil
}

// TokenSpendNext says whether the way holds a token, so that its next
// step is the spend (fix round 5, L7: the app holds the spend until the
// key is shown in a door read back from another store).
func (d *Device) TokenSpendNext() (bool, error) {
	unlock, err := d.lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	st, err := d.loadState()
	if err != nil || st == nil {
		return false, err
	}
	return st.Token != nil, nil
}

func keyMatches(pk *blindrsa.PublicKey, want [16]byte) bool {
	id := pagestore.TokenKeyID(pk)
	return subtle.ConstantTimeCompare(id[:len(want)], want[:]) == 1
}

// TokenStep does the step of the token's way that is due, if one is, and
// says when the next is due. done is true once the allocation is open (the
// state is then gone). a is the allocation key, version the counter
// `open` takes and renewVersion the one `renew` takes if `open` is refused
// (slice 4 holds all three; review 3a, L7: the package does not guess a
// counter). Each step that dials opens its own session and closes it. A
// step that fails and keeps the state returns the next try's time with
// its error.
func (d *Device) TokenStep(ctx context.Context, a ed25519.PrivateKey, version, renewVersion uint64) (next time.Time, done bool, err error) {
	unlock, err := d.lock()
	if err != nil {
		return time.Time{}, false, err
	}
	defer unlock()
	st, err := d.loadState()
	if err != nil {
		return time.Time{}, false, err
	}
	if st == nil {
		return time.Time{}, false, ErrNoToken
	}
	now := d.now()
	if st.Token == nil {
		if st.CodeExp == 0 || now.Unix() >= st.CodeExp {
			if err := d.dropState(); err != nil {
				return time.Time{}, false, err
			}
			return time.Time{}, false, ErrCodeExpired
		}
		if st.ClockPaused {
			return time.Time{}, false, ErrClockPaused
		}
		at := st.IssueAt
		if st.Key == nil {
			at = st.FetchAt
		}
		if at = max(at, st.RetryAt); now.Unix() < at {
			return time.Unix(at, 0), false, nil
		}
		if st.Key == nil {
			return d.fetchKey(ctx, st, now)
		}
		return d.issue(ctx, st, now)
	}
	if len(st.KeyID) != sha256.Size {
		// A token whose key id is not kept (a state written before 4b) is
		// never spent here either: the app compares the id before every
		// step, and this is the same rule, kept by the way itself (fix
		// round 4b, L4). CancelToken removes it.
		return time.Time{}, false, ErrStateDamaged
	}
	if now.Unix() < st.SpendAt {
		return time.Unix(st.SpendAt, 0), false, nil
	}
	return d.spend(ctx, st, now, a, version, renewVersion)
}

// failed keeps st after a fetch or an issue that failed for a reason that
// may pass, with its back-off: retryBase, doubled for each failure in a
// row up to RetrySpread, the second half of it drawn at random, and
// before the code's end (fix check 3a, N7: halfway there if the draw is
// past it).
func (d *Device) failed(st *tokenState, now time.Time, err error) (time.Time, bool, error) {
	st.Fails++
	b := retryBase << min(st.Fails-1, 16)
	b = min(b, RetrySpread)
	r, rerr := randDuration(b / 2)
	if rerr != nil {
		return time.Time{}, false, rerr
	}
	st.RetryAt = now.Add(b/2 + r).Unix()
	if half := now.Unix() + (st.CodeExp-now.Unix())/2; st.RetryAt >= st.CodeExp {
		st.RetryAt = max(half, now.Unix())
	}
	if serr := d.saveState(st); serr != nil {
		return time.Time{}, false, serr
	}
	return time.Unix(st.RetryAt, 0), false, err
}

// ended drops the state and says err, once.
func (d *Device) ended(err error) (time.Time, bool, error) {
	if derr := d.dropState(); derr != nil {
		return time.Time{}, false, derr
	}
	return time.Time{}, false, err
}

// fetchKey is step 2: the key, in a token session used for that alone.
func (d *Device) fetchKey(ctx context.Context, st *tokenState, now time.Time) (time.Time, bool, error) {
	want, ok := pagestore.CodeKeyID(st.Code)
	if !ok {
		return d.ended(ErrStateDamaged)
	}
	s, err := d.dial(ctx, KindToken)
	if err != nil {
		return d.failed(st, now, err)
	}
	pk, _, err := keySession{s}.tokenKey(ctx, want)
	s.close()
	if errors.Is(err, pagestore.ErrWrongKey) {
		// The store served a key the code does not name: asking again,
		// in another session, would let a store that keeps a key per
		// person try the next one.
		return d.ended(pagestore.ErrWrongKey)
	}
	if err != nil {
		return d.failed(st, now, err)
	}
	st.Key = pk.Bytes()
	st.Fails, st.RetryAt = 0, 0
	at, err := issueTime(now, st.CodeExp)
	if err != nil {
		return time.Time{}, false, err
	}
	st.IssueAt = at.Unix()
	if err := d.saveState(st); err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(st.IssueAt, 0), false, nil
}

// issue is step 3: the delay drawn, the period named, the code spent in
// another token session, and the token written down.
func (d *Device) issue(ctx context.Context, st *tokenState, now time.Time) (time.Time, bool, error) {
	pk, err := blindrsa.ParsePublicKey(st.Key)
	if err != nil {
		return d.ended(ErrStateDamaged)
	}
	want, ok := pagestore.CodeKeyID(st.Code)
	if !ok || !keyMatches(pk, want) {
		return d.ended(pagestore.ErrWrongKey)
	}
	spendAt, err := drawSpend(now)
	if err != nil {
		return time.Time{}, false, err
	}
	period := pagestore.Period(spendAt)
	req, blinded, err := pagestore.NewTokenRequest(pk, []byte(d.path.Store), period)
	if err != nil {
		return time.Time{}, false, err
	}
	// A reply lost on the way is asked for again with the same blinded
	// message, which the store answers again for an hour, up to three
	// times (slice 2b as built, item 5); each try is a session of its own.
	// The request's inverse is not kept on disk, so a device stopped here
	// needs another code. A refusal, or a store whose clock is not the
	// device's (the code was not sent), is not asked again in this step.
	var sig []byte
	for try := 0; ; try++ {
		var s *session
		if s, err = d.dial(ctx, KindToken); err == nil {
			sig, err = issueSession{s}.issue(ctx, st.Code, blinded)
			s.close()
		}
		if err == nil || errors.Is(err, pagestore.ErrRefused) || errors.Is(err, pagestore.ErrStoreClock) || try == issueTries-1 || ctx.Err() != nil {
			break
		}
	}
	if errors.Is(err, pagestore.ErrStoreClock) {
		// Each ask is the store's yes or no about this device's clock, and
		// the code names the person: no ask of its own accord (fix check
		// 3a, N2).
		if st.ClockAsks++; st.ClockAsks >= clockTries {
			return d.ended(fmt.Errorf("%w: %w", ErrClockGaveUp, err))
		}
		st.ClockPaused = true
		if serr := d.saveState(st); serr != nil {
			return time.Time{}, false, serr
		}
		return time.Time{}, false, err
	}
	if errors.Is(err, pagestore.ErrRefused) {
		// Spent, expired or mistyped; or a store out of its day's budget,
		// or failing to sign: the reply does not say which (fix check 3a,
		// N4). Asked again later, as a spend is, and dropped at the
		// issueRefusals'th.
		if st.CodeRefused++; st.CodeRefused >= issueRefusals {
			return d.ended(fmt.Errorf("%w: %w", ErrCodeRefused, err))
		}
		at, ok, rerr := drawRetry(now, time.Unix(st.CodeExp, 0))
		if rerr != nil {
			return time.Time{}, false, rerr
		}
		if !ok {
			return d.ended(fmt.Errorf("%w: %w", ErrCodeExpired, err))
		}
		st.RetryAt = at.Unix()
		if serr := d.saveState(st); serr != nil {
			return time.Time{}, false, serr
		}
		return at, false, fmt.Errorf("pagenet: the store refused the code; it is kept and asked again later: %w", err)
	}
	if err != nil {
		return d.failed(st, now, err)
	}
	tok, err := req.Finalize(sig)
	if err != nil {
		// A signature that does not finalize is a store that signed with
		// another key, or signed nothing: the code is spent there.
		return d.ended(fmt.Errorf("%w: %w", ErrCodeRefused, err))
	}
	kid := pagestore.TokenKeyID(pk)
	*st = tokenState{Store: st.Store, Token: tok, KeyID: kid[:], Period: period, SpendAt: spendAt.Unix()}
	if err := d.saveState(st); err != nil {
		return time.Time{}, false, err
	}
	return spendAt, false, nil
}

// periodDeadline is the last moment a token of period p is spent: its
// period's end less boundaryGuard, so a store whose clock is up to
// TokenSkew ahead is still in p.
func periodDeadline(p uint32) time.Time {
	return time.Unix((int64(p)+1)*pagestore.TokenPeriod, 0).Add(-boundaryGuard)
}

// spend is step 4, in a write session.
func (d *Device) spend(ctx context.Context, st *tokenState, now time.Time, a ed25519.PrivateKey, version, renewVersion uint64) (time.Time, bool, error) {
	deadline := periodDeadline(st.Period)
	if !now.Before(deadline) {
		return d.ended(ErrTokenLapsed)
	}
	refused := false
	w, err := d.OpenWrite(ctx)
	if err == nil {
		err = w.Open(ctx, a, "token", st.Token, version)
		var we *pagestore.WriterError
		switch {
		case err == nil:
		case errors.As(err, &we) && we.Code == pagestore.CodeRemoved:
			err = ErrPageRemoved
		case errors.As(err, &we) && we.Code == pagestore.CodeFull:
		case errors.Is(err, pagestore.ErrRefused) || errors.As(err, &we) && we.Code == pagestore.CodeRefused:
			// The allocation may be open already (an earlier open whose
			// OK was lost): renew says so, a stale counter included.
			rerr := w.Renew(ctx, a, renewVersion)
			if rerr == nil || errors.As(rerr, &we) && we.Code == pagestore.CodeStale {
				err = nil
			} else {
				refused = true
			}
		}
		w.Close()
	}
	if err == nil {
		if derr := d.dropState(); derr != nil {
			return time.Time{}, false, derr
		}
		return time.Time{}, true, nil
	}
	if errors.Is(err, ErrPageRemoved) {
		return d.ended(err)
	}
	if refused {
		if st.Refused++; st.Refused >= spendTries {
			return d.ended(fmt.Errorf("%w: %w", ErrTokenRefused, err))
		}
	}
	// Kept: tried again later in its period, before its deadline.
	at, ok, rerr := drawRetry(now, deadline)
	if rerr != nil {
		return time.Time{}, false, rerr
	}
	if !ok {
		return d.ended(fmt.Errorf("%w: %w", ErrTokenLapsed, err))
	}
	st.SpendAt = at.Unix()
	if serr := d.saveState(st); serr != nil {
		return time.Time{}, false, serr
	}
	return at, false, fmt.Errorf("pagenet: the token is kept and tried again later: %w", err)
}

// drawRetry draws a failed spend's next try: a minute plus a random part
// of RetrySpread from now, and before deadline (drawn within what is left
// if the first draw is past it). ok is false when less than a minute is
// left: the token cannot be tried again in its period.
func drawRetry(now, deadline time.Time) (time.Time, bool, error) {
	left := deadline.Sub(now) - time.Minute
	if left <= time.Second {
		return time.Time{}, false, nil
	}
	r, err := randDuration(min(RetrySpread, left))
	if err != nil {
		return time.Time{}, false, err
	}
	return now.Add(time.Minute + r), true, nil
}

// drawSpend draws the spend's time: now plus a uniform delay from
// SpendFloor to below SpendDelay, drawn again while it falls within
// boundaryGuard of a period boundary. A draw falls there with odds of at most ten minutes in two
// days, so a thousand in a row do not happen; they end in an error, not
// a loop.
func drawSpend(now time.Time) (time.Time, error) {
	for range 1000 {
		d, err := randDuration(SpendDelay - SpendFloor)
		if err != nil {
			return time.Time{}, err
		}
		t := now.Add(SpendFloor + d)
		if nearBoundary(t) {
			continue
		}
		return t, nil
	}
	return time.Time{}, errors.New("pagenet: no spend time drawn away from a period boundary")
}

// nearBoundary says whether t is within boundaryGuard of the start or the
// end of its period.
func nearBoundary(t time.Time) bool {
	off := t.Unix() % pagestore.TokenPeriod
	g := int64(boundaryGuard / time.Second)
	return off < g || pagestore.TokenPeriod-off <= g
}

// randDuration is uniform in [0, max), to the second.
func randDuration(max time.Duration) (time.Duration, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max/time.Second)))
	if err != nil {
		return 0, err
	}
	return time.Duration(n.Int64()) * time.Second, nil
}
