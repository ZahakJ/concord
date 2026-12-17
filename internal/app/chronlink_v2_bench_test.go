package app

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

// BenchmarkLinkViewV2: the same 200 links, each on a v1 claim bound to its
// pid with the v2 signature beside it, and the table carrying ids.
func BenchmarkLinkViewV2(b *testing.B) {
	pid := func(i int) string { return hex.EncodeToString(bytes.Repeat([]byte{byte(i), 0x5a}, 8)) }
	entry := func(i int, k *identity.Identity, a chronicleAuthor) linkEntry {
		id := bytes.Repeat([]byte{byte(i)}, 16)
		at := int64(1797163200)
		ph := portraitHash(a.Avatar)
		marker := pidMarker(pid(i))
		return linkEntry{Author: i, Key: k.PublicKey(), Evidence: []linkEvidence{{
			Kind: evHand, ID: hex.EncodeToString(id), At: at, Confirmed: at, ConfirmedBy: "owner", Basis: basisWord,
			DiscordTyped: marker, Name: a.Name, Portrait: hex.EncodeToString(ph[:]),
			Accept:  k.Sign(claimSigningBytes("g1", a.Name, ph, id, k.PublicKey(), marker, at)),
			Accept2: k.Sign(consentSigningBytes("g1", pidBytes(pid(i)), a.Name, ph, id, k.PublicKey(), at, nil)),
		}}}
	}
	tweak := func(t *linkTable) {
		for i := range t.Links {
			t.IDs = append(t.IDs, linkID{Author: i, Pid: pid(i), C: hex.EncodeToString(bytes.Repeat([]byte{byte(i)}, 32))})
		}
	}
	s, m := benchLinkSetup(b, benchLinks, entry, tweak)
	benchLinkView(b, s, m)
}
