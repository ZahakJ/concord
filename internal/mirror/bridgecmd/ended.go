package bridgecmd

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/mirror"
)

// Ending the mirror (docs/DISCORD-BRIDGE.md 14.1). The owner signs the
// policy's "off" edition; the bridge that reads it erases its bot token and
// stops, wherever it runs: as the app's child on this computer or another,
// or as concord --bridge. Nothing waits for the app that signed it.
//
// A token kept after the end is the start of a reconnect, not something the
// end meant to erase: the wizard keeps the new token before it signs the
// new policy. So the edition of the policy this bridge held when it kept
// the token (its signer, seq and nonce; none when it held none) is sealed
// beside it, and an "off" edition erases the token unless it is that very
// edition. A store only moves forward, so another edition is a later one,
// whoever signed it (a new owner counts from his own seq) and whatever two
// computers' clocks say.

// ErrMirrorEnded: the owner ended the mirror, and the token is erased.
var ErrMirrorEnded = errors.New("the owner ended the mirror; the bot token is erased")

// secretTokenEdition names the policy edition held when the token was kept.
const secretTokenEdition = "mirror.token.edition"

// endPoll is how often the bridge looks for the end.
var endPoll = 5 * time.Second

// tokenMu orders keeping and erasing the token in this process, so an end
// decided against one token never erases another kept meanwhile.
var tokenMu sync.Mutex

// policies is what the bridge reads of its guilds' policies.
type policies interface {
	Guilds() []domain.Guild
	MirrorPolicy(guildID, net string) *app.BridgePolicy
	BridgeState() app.MirrorState
}

// edition names a policy edition: who signed it, its seq and its nonce.
func edition(p *app.BridgePolicy) string {
	if p == nil {
		return ""
	}
	return p.Signer + "/" + strconv.FormatInt(p.Seq, 10) + "/" + strconv.FormatUint(uint64(p.Nonce), 10)
}

// heldEdition is the edition of the policy that names this bridge, or ""
// (one bridge serves one guild).
func heldEdition(w policies) string {
	for _, g := range w.Guilds() {
		if p := w.MirrorPolicy(g.ID, "discord"); p != nil {
			return edition(p)
		}
	}
	return ""
}

// sealToken keeps the token and the edition it was kept under.
func sealToken(w policies, raw []byte) error {
	tokenMu.Lock()
	defer tokenMu.Unlock()
	st := w.BridgeState()
	// The edition first: a token is never kept without one.
	if err := st.SetMirrorSecret(secretTokenEdition, []byte(heldEdition(w))); err != nil {
		return err
	}
	return st.SetMirrorSecret(mirror.SecretToken, raw)
}

// forgetToken erases the token and its edition.
func forgetToken(st app.MirrorState) error {
	tokenMu.Lock()
	defer tokenMu.Unlock()
	return eraseLocked(st)
}

func eraseLocked(st app.MirrorState) error {
	d, ok := st.(interface{ DeleteMirrorSecret(string) error })
	if !ok {
		return errors.New("this store cannot erase the token")
	}
	if err := d.DeleteMirrorSecret(mirror.SecretToken); err != nil {
		return err
	}
	return d.DeleteMirrorSecret(secretTokenEdition)
}

// endedForToken reports whether pol ends the mirror for the token held: a
// token is held, pol is off, and it is not the edition the token was kept
// under. A token kept with no edition (before this was built) was kept
// before any end.
func endedForToken(st app.MirrorState, pol *app.BridgePolicy) bool {
	if pol == nil || pol.State != "off" {
		return false
	}
	if _, ok, err := st.MirrorSecret(mirror.SecretToken); err != nil || !ok {
		return false
	}
	raw, ok, err := st.MirrorSecret(secretTokenEdition)
	if err != nil {
		return false
	}
	return !ok || string(raw) != edition(pol)
}

// endIfEnded erases the token when a policy naming this bridge ends it,
// deciding, erasing and telling ended (when set) under one lock, so no
// token is kept in between. It reports whether it erased.
func endIfEnded(w policies, ended func()) (bool, error) {
	tokenMu.Lock()
	defer tokenMu.Unlock()
	st := w.BridgeState()
	for _, g := range w.Guilds() {
		if endedForToken(st, w.MirrorPolicy(g.ID, "discord")) {
			if err := eraseLocked(st); err != nil {
				return false, err
			}
			if ended != nil {
				ended()
			}
			return true, nil
		}
	}
	return false, nil
}

// tokenHeld reports whether a token is sealed here now.
func tokenHeld(st app.MirrorState) bool {
	tokenMu.Lock()
	defer tokenMu.Unlock()
	_, ok, err := st.MirrorSecret(mirror.SecretToken)
	return err == nil && ok
}

// awaitLive returns the guild's policy once it is not off. An end of the
// token held erases it and returns ErrMirrorEnded; an off policy older than
// the token (a reconnect whose new policy is on its way) is waited out.
func awaitLive(ctx context.Context, w policies, guild string, pol *app.BridgePolicy) (*app.BridgePolicy, error) {
	for pol == nil || pol.State == "off" {
		erased, err := endIfEnded(w, nil)
		if err != nil {
			return nil, err
		}
		if erased {
			return nil, ErrMirrorEnded
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(endPoll):
		}
		pol = w.MirrorPolicy(guild, "discord")
	}
	return pol, nil
}

// watchEnd looks for the end until ctx ends, and calls ended each time it
// erases a token: a reconnect keeps a new one, which a later end erases.
func watchEnd(ctx context.Context, w policies, ended func()) {
	t := time.NewTicker(endPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		_, _ = endIfEnded(w, ended)
	}
}
