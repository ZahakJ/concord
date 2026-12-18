package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ZahakJ/concord/internal/app"
)

// The correspondence of archive authors to personas, and the code watch
// (docs/DISCORD-BRIDGE.md 15.2 and 15.5).
//
// Every archived message id is a Discord message id. For each archive author
// the bridge asks Discord who wrote one of their archived messages, and so
// learns the persona id of the account behind the author without the
// Discord id ever leaving this process. It proposes the result to the
// owner, who alone signs it into the guild.

const (
	// samplesPerAuthor: archived messages tried for each author before the
	// author is left unmatched.
	samplesPerAuthor = 3
	// republishEvery: the proposal and the checks are sent again for an
	// owner's device that was away.
	republishEvery  = time.Hour
	secretMapPrefix = "mirror.personamap."
)

// matchArchive works out the proposal for the guild's archive, once per
// archive (kept in the sealed state), and sends it.
func (r *Runner) matchArchive(ctx context.Context) {
	chron, n, _, err := r.core.ArchiveAuthorSamples(r.guild, 0)
	if err != nil || chron == "" {
		return // no archive: nothing to match
	}
	key := secretMapPrefix + chron
	var pm app.PersonaMap
	if raw, ok, err := r.st.MirrorSecret(key); err == nil && ok {
		_ = json.Unmarshal(raw, &pm)
	}
	if pm.Chronicle != chron {
		var samples map[int][]app.ArchiveSample
		chron2, n2, got, err := r.core.ArchiveAuthorSamples(r.guild, samplesPerAuthor)
		if err != nil || chron2 != chron {
			if err != nil {
				r.logf("mirror: archive authors: %v", err)
			}
			return
		}
		n, samples = n2, got
		r.mu.Lock()
		space := r.space
		r.mu.Unlock()
		pm = app.PersonaMap{Net: r.net, Chronicle: chron, Complete: true, Seq: r.now().Unix()}
		byPid := map[string]int{}
		for ix := 0; ix < n; ix++ {
			for _, smp := range samples[ix] {
				a, ok, err := r.ad.MessageAuthor(ctx, RoomID(smp.Channel), smp.ID)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					// Not an answer about the message: the author is tried
					// again at the next start.
					r.logf("mirror: archive author %d: %v", ix, err)
					pm.Complete = false
					break
				}
				if !ok || a.ID == "" || a.Bot {
					continue
				}
				pid := app.PersonaID(r.kPersona, r.net, space, a.ID)
				if prev, dup := byPid[pid]; dup {
					// Two archive authors of one account: neither is
					// matched, rather than one by chance.
					byPid[pid] = -1
					_ = prev
				} else {
					byPid[pid] = ix
				}
				break
			}
		}
		for pid, ix := range byPid {
			if ix >= 0 {
				pm.Map = append(pm.Map, app.PersonaMapEntry{Author: ix, Pid: pid})
			}
		}
		if pm.Complete {
			if raw, err := json.Marshal(pm); err == nil {
				_ = r.st.SetMirrorSecret(key, raw)
			}
		}
	}
	if err := r.core.PublishPersonaMap(r.guild, pm); err != nil && !errors.Is(err, context.Canceled) {
		r.logf("mirror: persona map: %v", err)
	}
}

// linkCodes hands a message a person wrote to the code watch, with where it
// is on Discord.
func (r *Runner) linkCodes(rm *room, e Event, pid string) {
	if pid == "" || e.Text == "" {
		return
	}
	r.mu.Lock()
	space := r.space
	r.mu.Unlock()
	post := space + "/" + string(rm.id) + "/" + e.ID
	if n := r.core.MirrorLinkCodes(r.guild, app.LinkCodeInput{Net: r.net, Pid: pid, Post: post, Text: e.Text}); n > 0 {
		r.logf("mirror: room %s: a link code checked", rm.id)
	}
}

const secretProfile = "mirror.profile"

// syncProfile makes the bridge account's profile the bot's when the bot's
// name, picture or about text changed since it last did (15.8). The picture
// comes through the token-free file client and is redrawn by the core.
func (r *Runner) syncProfile(ctx context.Context) {
	p, err := r.ad.Profile(ctx)
	if err != nil {
		r.logf("mirror: profile: %v", err)
		return
	}
	key := p.Name + "\x00" + p.Picture + "\x00" + p.About
	if was, ok, err := r.st.MirrorSecret(secretProfile); err == nil && ok && string(was) == key {
		return
	}
	in := app.MirrorProfileInput{Name: p.Name, About: p.About}
	if p.Picture != "" {
		fctx, cancel := context.WithTimeout(ctx, pictureWait)
		var buf bytes.Buffer
		_, err := r.ad.Fetch(fctx, MediaRef{URL: p.Picture}, &buf, pictureCap)
		cancel()
		if err != nil {
			r.logf("mirror: profile picture: %v", err)
			return // tried again at the next describe
		}
		in.Avatar = buf.Bytes()
	}
	if err := r.core.SetMirrorProfile(in); err != nil {
		r.logf("mirror: profile: %v", err)
		return
	}
	_ = r.st.SetMirrorSecret(secretProfile, []byte(key))
}
