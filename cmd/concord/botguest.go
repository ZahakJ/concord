package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/ZahakJ/concord/internal/domain"
)

// A meeting's browser guest has no key of its own. What a guest says is
// relayed into the group under the host's signature, kind "guest", with the
// guest's typed name in the message (app/guest.go). The signature is the
// host's, but the words are not, so the bot API must never report them with
// the host's fingerprint as sender: a script that gives its owner authority
// by fingerprint would take orders from anyone holding the meeting link.
//
// The rule is the app's own (frontend/src/Message.svelte, "guest"): kind
// "guest" is believed only in a meeting guild and only when the meeting's
// owner signed it. Anywhere else the bot API still reports a guest line, under
// an identity of its own, because a member can relay guests honestly too (any
// member can copy a meeting's guest link) and a line must never become an
// account's own words by failing the owner check.

// author is who a message speaks for, as the bot API reports it: the sender
// to put on the line, the name to show, the kind, and for a guest line the
// account whose key relayed it.
func (b *bot) author(g domain.Guild, m domain.Message) (sender, name, kind, relayedBy string) {
	signer := b.svc.AccountFingerprintOf(m.Sender)
	if m.Kind == "guest" {
		if b.genuineGuest(g, signer) {
			name = m.Name
			if name == "" {
				name = "Guest"
			}
			return guestSender("concord bot guest", g.ID, signer, m.Name), name, "guest", signer
		}
		// Not relayed by the meeting's current owner: a member who set the
		// kind by hand, or an honest member who copied the meeting's guest
		// link, or a host who has since handed the meeting on. Which it is
		// cannot be told from here, so it is never reported as the signer's
		// own words (a bot that trusts its owner by fingerprint would obey
		// the guest of an owner who hosted guests in someone else's meeting).
		// It stays a guest line with an identity of its own, kept apart from
		// a genuine guest's; relayedBy names who relayed it.
		name = m.Name
		if name == "" {
			name = "Guest"
		}
		return guestSender("concord bot unowned guest", g.ID, signer, m.Name), name, "guest", signer
	}
	name = b.svc.NickOf(g.ID, signer)
	if name == "" && m.Kind == "" {
		name = m.Name
	}
	if name == "" {
		name = b.svc.ProfileName(signer)
	}
	return signer, name, m.Kind, ""
}

// genuineGuest reports whether a guest line signed by signer in g was relayed
// by the meeting's host.
func (b *bot) genuineGuest(g domain.Guild, signer string) bool {
	if g.Kind != "meeting" || signer == "" {
		return false
	}
	owner := ""
	if o, ok := b.svc.(interface{ GuildOwnerFingerprint(string) string }); ok {
		owner = o.GuildOwnerFingerprint(g.ID)
	}
	if owner == "" && len(g.OwnerID) > 0 {
		owner = b.svc.AccountFingerprintOf(g.OwnerID)
	}
	return owner != "" && signer == owner
}

// guestSender is the sender a guest's lines carry: "guest:" and 64 bits of a
// hash over the meeting, its host and the guest's name. It is the same for
// one guest's lines in one meeting, differs between two names, and cannot be
// mistaken for an account fingerprint (those are grouped base32). It proves
// nothing about who typed the words: a guest's name is whatever they typed.
func guestSender(domain, guildID, host, name string) string {
	h := sha256.Sum256([]byte(domain + "\x00" + guildID + "\x00" + host + "\x00" + name))
	return "guest:" + hex.EncodeToString(h[:8])
}

// guestRows rewrites what a "call" answers so a guest's line never carries
// the relaying account's fingerprint as its sender. The bridge's own views
// (Messages, search, threads and the rest) report the signer, which is right
// for the app, which draws a guest line from its kind; a bot that trusts a
// fingerprint would not look. Every object with kind "guest" and a sender is
// given the same guest identity a live event carries (author), and relayedBy
// names the account that relayed it. Anything without a guest line is
// returned as it was.
func (b *bot) guestRows(v any) any {
	raw, err := json.Marshal(v)
	if err != nil || !bytes.Contains(raw, []byte(`"guest"`)) {
		return v
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var x any
	if dec.Decode(&x) != nil {
		return v
	}
	guilds := b.guilds()
	var walk func(n any, channelID string)
	walk = func(n any, channelID string) {
		switch t := n.(type) {
		case []any:
			for _, e := range t {
				walk(e, channelID)
			}
		case map[string]any:
			if c, ok := t["channelId"].(string); ok && c != "" {
				channelID = c
			}
			if k, _ := t["kind"].(string); k == "guest" {
				if _, has := t["sender"]; has {
					signer, _ := t["sender"].(string)
					name, _ := t["senderName"].(string)
					if n, ok := t["name"].(string); ok && name == "" {
						name = n
					}
					sender := "guest"
					if g, _, err := resolveChannel(guilds, channelID); err == nil && signer != "" {
						dom := "concord bot unowned guest"
						if b.genuineGuest(g, signer) {
							dom = "concord bot guest"
						}
						sender = guestSender(dom, g.ID, signer, name)
					}
					t["sender"] = sender
					t["relayedBy"] = signer
				}
			}
			for _, e := range t {
				walk(e, channelID)
			}
		}
	}
	walk(x, "")
	return x
}
