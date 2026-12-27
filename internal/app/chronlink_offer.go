package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"

	"github.com/ZahakJ/concord/internal/mbxseal"
)

// Blind offers (docs/MIGRATION-DISCORD.md 2.19; the design's 4.7).
//
// The owner hands a name to one account without publishing whom he believes
// it to be. An offer sits on the name's register entry, under the owner's
// signature, as
//
//	"offer": { "to": "<hex>", "seal": "<base64>", "at": 1797120000, "via": "member" }
//
//	o    = 16 bytes, the offer id; the consent that accepts it cites it
//	to   = SHA-256("concord-persona-offer/v1" | guild | pid | o | K)
//	seal = o sealed to the account K with the mailbox seal, version 2
//
// every field length-prefixed as every signed string is. The seal is made to
// the keys of a mailbox advert signed by K (internal/mbxseal): every device
// of the account derives the same pair, so each opens it, and no other
// account does. There is no classical seal for an offer: a recording of the
// table would stay readable for as long as the table is kept, so a member
// whose advert the owner has not seen gets no offer until one arrives.
//
// An offer is in force for 90 days from at. While it is, the name is closed
// to everyone but the addressee, whose consent v2 names o: a consent
// satisfies the offer when SHA-256(label | guild | pid | o | consent key)
// equals to. Before acceptance, the table lets nobody with the member list
// find the addressee: to hides K behind o, and o is only in the seal.
//
// A build from before offers reads any offer on an entry as closing the name
// to everyone, the safe direction, and relays the table byte for byte.

const (
	offerDomain        = "concord-persona-offer/v1"
	offerDeclineDomain = "concord-persona-offer-decline/v1"
	offerIDDomain      = "concord-persona-offer-id/v1"

	offerViaMember = "member"
	// offerViaInvite is read for the design's offer to someone not here:
	// it has no seal, so no consent ever satisfies it, and it closes the
	// name while it stands. This build hands a name to someone not here by
	// holding it and minting a personal invite instead, and makes none.
	offerViaInvite = "invite"

	offerIDSize = 16
	// offerSealSize is the exact length of a seal: the mailbox envelope of
	// a 16-byte offer id.
	offerSealSize = mbxseal.V2Overhead + offerIDSize
	// maxOfferAge is how long an offer is in force.
	maxOfferAge = 90 * 24 * 3600
)

// custodyOffer is the offer on one register entry.
type custodyOffer struct {
	To   string `json:"to"`
	Seal string `json:"seal,omitempty"`
	At   int64  `json:"at"`
	Via  string `json:"via"`
}

// offerTo is the commitment to the addressee: hex of SHA-256 over the
// domain, the guild, the pid and o and K as raw bytes.
func offerTo(guildID, pid string, o, key []byte) string {
	sum := sha256.Sum256(lpString([]byte(offerDomain), []byte(guildID), pidBytes(pid), o, key))
	return hex.EncodeToString(sum[:])
}

// offerDeclineMAC is the decline's tag: only someone who holds o (the
// addressee, and the owner who made it) can make or check it.
func offerDeclineMAC(o []byte, guildID, to string) []byte {
	m := hmac.New(sha256.New, o)
	m.Write(lpString([]byte(offerDeclineDomain), []byte(guildID), []byte(to)))
	return m.Sum(nil)
}

// offerID is the owner's o for an offer of pid to the account key at a
// time: derived from his persona key, so every device of his account can
// make it again to check a decline, and nobody else can.
func offerID(personaKey []byte, pid string, key []byte, at int64) []byte {
	var t [8]byte
	binary.BigEndian.PutUint64(t[:], uint64(at))
	m := hmac.New(sha256.New, personaKey)
	m.Write(lpString([]byte(offerIDDomain), pidBytes(pid), key, t[:]))
	return m.Sum(nil)[:offerIDSize]
}

// parseOffer reads an entry's offer strictly. A seal of any other length,
// or one that is not a version 2 envelope, makes the offer malformed, and a
// malformed offer voids its entry (the name reads as held).
func parseOffer(raw json.RawMessage) (custodyOffer, bool) {
	var o custodyOffer
	if len(raw) == 0 || string(raw) == "null" {
		return o, false
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return custodyOffer{}, false
	}
	if !hex64Re.MatchString(o.To) || o.At <= 0 {
		return custodyOffer{}, false
	}
	switch o.Via {
	case offerViaMember:
		b := o.sealBytes()
		if len(b) != offerSealSize || b[0] != 0x02 {
			return custodyOffer{}, false
		}
	case offerViaInvite:
		if o.Seal != "" {
			return custodyOffer{}, false
		}
	default:
		return custodyOffer{}, false
	}
	return o, true
}

func (o custodyOffer) sealBytes() []byte {
	b, err := base64.StdEncoding.Strict().DecodeString(o.Seal)
	if err != nil || base64.StdEncoding.EncodeToString(b) != o.Seal {
		return nil
	}
	return b
}

// inForce: no more than a day ahead of this clock and no older than 90
// days. Worked out again from the signed time on every read.
func (o custodyOffer) inForce(now int64) bool {
	return o.At > 0 && o.At <= now+maxLinkClaimSkew && now-o.At <= maxOfferAge
}

func (o custodyOffer) raw() json.RawMessage {
	b, _ := json.Marshal(o)
	return b
}

// sealOffer seals o to an account's mailbox keys, version 2 only.
func sealOffer(to mbxseal.Public, o []byte) (string, error) {
	env, err := mbxseal.Seal(to, o)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(env), nil
}

// openOffer is the offer id inside a seal this account opens, version 2
// only, and only when the commitment then names this account for pid.
func openOffer(keys *mbxseal.Keys, guildID, pid string, key []byte, off custodyOffer) ([]byte, bool) {
	if keys == nil || off.Via != offerViaMember {
		return nil, false
	}
	o, err := keys.OpenV2(off.sealBytes())
	if err != nil || len(o) != offerIDSize {
		return nil, false
	}
	if !hmac.Equal([]byte(offerTo(guildID, pid, o, key)), []byte(off.To)) {
		return nil, false
	}
	return o, true
}

// offerSatisfied: a consent by key citing offer id o satisfies off on pid.
func offerSatisfied(guildID, pid string, o, key []byte, off custodyOffer) bool {
	return len(o) == offerIDSize && hmac.Equal([]byte(offerTo(guildID, pid, o, key)), []byte(off.To))
}
