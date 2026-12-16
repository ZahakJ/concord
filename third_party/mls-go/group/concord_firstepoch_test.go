package group

// Concord-added (not part of upstream mls-go).

import (
	"bytes"
	"testing"

	"github.com/thomas-vilte/mls-go/ciphersuite"
	"github.com/thomas-vilte/mls-go/credentials"
	"github.com/thomas-vilte/mls-go/keypackages"
	"github.com/thomas-vilte/mls-go/schedule"
)

// A new group's first epoch must not be computable from its GroupContext.
// Upstream derived it from an all-zero init secret and an all-zero commit
// secret, so it was exactly that; this recomputes upstream's derivation and
// requires the group's secrets to differ from it, and two groups with the
// same id and creator to differ from each other.
func TestANewGroupsFirstEpochIsRandom(t *testing.T) {
	cs := ciphersuite.MLS128DHKEMX25519
	cred, _, err := credentials.GenerateCredentialWithKeyForCS([]byte("creator"), cs)
	if err != nil {
		t.Fatal(err)
	}
	kp, priv, err := keypackages.Generate(cred, cs)
	if err != nil {
		t.Fatal(err)
	}
	gid := NewGroupID([]byte("the same group id"))
	make1 := func() *Group {
		g, err := NewGroup(gid, cs, kp, priv)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	a, b := make1(), make1()
	if !bytes.Equal(a.GroupContext().Marshal(), b.GroupContext().Marshal()) {
		t.Fatal("the two groups do not share a GroupContext, so the test shows nothing")
	}

	ks := schedule.NewKeySchedule(cs, ciphersuite.ZeroSecretCS(cs))
	ks.SetCommitSecret(ciphersuite.ZeroSecretCS(cs))
	gc := a.GroupContext().Marshal()
	if _, err := ks.ComputeJoinerSecret(gc); err != nil {
		t.Fatal(err)
	}
	if _, err := ks.ComputePskSecret(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ks.ComputeEpochSecret(gc); err != nil {
		t.Fatal(err)
	}
	fromZeros, err := ks.DeriveEpochSecrets()
	if err != nil {
		t.Fatal(err)
	}

	exporter := func(g *Group) []byte { return g.EpochSecrets().ExporterSecret.AsSlice() }
	init := func(g *Group) []byte { return g.EpochSecrets().InitSecret.AsSlice() }
	if bytes.Equal(exporter(a), fromZeros.ExporterSecret.AsSlice()) || bytes.Equal(init(a), fromZeros.InitSecret.AsSlice()) {
		t.Fatal("the first epoch's secrets are a function of the GroupContext alone")
	}
	if bytes.Equal(exporter(a), exporter(b)) || bytes.Equal(init(a), init(b)) {
		t.Fatal("two groups with one GroupContext share their first epoch's secrets")
	}
}
