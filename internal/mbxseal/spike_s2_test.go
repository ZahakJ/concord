package mbxseal

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"
)

// Spike S2 (docs/MIGRATION-DISCORD.md 2.19): can the owner's device seal a
// 16-byte offer id to a member's account, from what it already holds, with
// no interaction, so that every device of that account opens it and no
// other account does?
//
// The mailbox keys are derived from the account seed, so they are the same
// on every device of the account, and every device publishes them in an
// advert signed by the account key, carried in profile announces. The owner
// verifies the advert against the account key the offer is for and seals
// to its keys; the member's other device, which never spoke to the owner,
// opens it.
func TestSpikeS2SealOfferToAccount(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	seed := priv.Seed()
	phone, _ := DeriveKeys(seed)
	desktop, _ := DeriveKeys(seed)
	devPhone := make([]byte, 32)
	_, _ = rand.Read(devPhone)
	advert, err := SignAdvert(priv, devPhone, phone.Public())
	if err != nil {
		t.Fatal(err)
	}

	// The owner holds the member's account key (the member list) and the
	// advert (a profile announce). Nothing else, and no message back.
	a, err := ParseAdvert(advert)
	if err != nil || !bytes.Equal(a.Account, pub) {
		t.Fatal("the advert does not verify under the member's account key")
	}
	o := make([]byte, 16)
	_, _ = rand.Read(o)
	seal, err := Seal(a.Pub, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("seal: %d bytes for a 16-byte offer id (64 offers: %d KiB of a 384 KiB table)", len(seal), 64*len(seal)/1024)

	// Every device of the account opens it: the desktop never sent an advert.
	got, v, err := desktop.Open(seal)
	if err != nil || v != 2 || !bytes.Equal(got, o) {
		t.Fatalf("the member's other device did not open the offer: %v", err)
	}

	// Another account does not.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	stranger, _ := DeriveKeys(other.Seed())
	if _, _, err := stranger.Open(seal); err == nil {
		t.Fatal("another account opened the offer")
	}

	// 64 trial openings, the most a new edition can ask of a member.
	seals := make([][]byte, 64)
	for i := range seals {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		ks, _ := DeriveKeys(k.Seed())
		seals[i], _ = Seal(ks.Public(), o)
	}
	start := time.Now()
	for _, s := range seals {
		_, _, _ = desktop.Open(s)
	}
	t.Logf("64 trial openings: %v", time.Since(start))
}
