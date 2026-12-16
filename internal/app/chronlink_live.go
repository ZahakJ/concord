package app

import (
	"encoding/binary"
)

// The live record of older builds (docs/DISCORD-BRIDGE.md 8.5).
//
// Until 16 December 2026 a link reached mirrored rows only with a record of
// its own, the member's signature over the evidence and on/off, kept beside
// the look under "live:<kind>". The claim now carries that consent (the
// claim sheet says so), and a confirmed link reaches mirrored rows as it
// reaches archived ones (linkDrawn). Records from older builds are still
// verified, stored and relayed under this domain, and never read for
// drawing.

const (
	linkLiveDomain = "concord-bridge-link-live/v1"
	liveKindPrefix = "live:"
)

// liveSigningBytes: domain, guild id, network, evidence kind, evidence id,
// account pubkey, on as one byte, n as eight bytes big-endian, each
// length-prefixed.
func liveSigningBytes(guildID string, key []byte, kind string, evidence []byte, on bool, n uint64) []byte {
	b := byte(0)
	if on {
		b = 1
	}
	var nb [8]byte
	binary.BigEndian.PutUint64(nb[:], n)
	return lpString([]byte(linkLiveDomain), []byte(guildID), []byte("discord"), []byte(kind), evidence, key, []byte{b}, nb[:])
}
