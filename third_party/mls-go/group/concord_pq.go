package group

// This file is a Concord-added patch (not part of upstream mls-go). It is
// what Concord's post-quantum welcome needs from a group and nothing else:
// see docs/POST-QUANTUM.md and internal/crypto/mls/pq.go in the Concord tree.

import (
	"crypto/rand"
	"errors"
	"slices"

	"github.com/thomas-vilte/mls-go/schedule"
	"github.com/thomas-vilte/mls-go/treesync"
)

// JoinFacts is what the welcome a group was joined from said, kept only on
// the Group value JoinFromWelcome returns (it is not stored).
type JoinFacts struct {
	// Signer is the leaf that signed the welcome's GroupInfo: the committer.
	Signer LeafNodeIndex
	// PSKs are the pre-shared keys the welcome's epoch was derived with.
	PSKs []PskID
}

// JoinFacts returns the facts of the welcome this value was joined from, or
// nil for a group that was created, loaded from storage, or joined some other
// way.
func (g *Group) JoinFacts() *JoinFacts { return g.joinFacts }

// SetAdvertisedExtensions makes every leaf this client writes for itself in
// a commit list types in capabilities.extensions, beside what its leaf lists
// already. It is not stored: the client sets it on each group it loads.
func (g *Group) SetAdvertisedExtensions(types []uint16) {
	g.advertised = append([]uint16(nil), types...)
}

// withAdvertised returns caps with the advertised types added. caps belongs
// to the tree, so a copy is changed, never caps itself.
func (g *Group) withAdvertised(caps *treesync.LeafNodeCapabilities) *treesync.LeafNodeCapabilities {
	missing := false
	for _, t := range g.advertised {
		if !slices.Contains(caps.Extensions, t) {
			missing = true
		}
	}
	if !missing {
		return caps
	}
	out := &treesync.LeafNodeCapabilities{
		ProtocolVersions: append([]uint16(nil), caps.ProtocolVersions...),
		CipherSuites:     append([]uint16(nil), caps.CipherSuites...),
		Extensions:       append([]uint16(nil), caps.Extensions...),
		Proposals:        append([]uint16(nil), caps.Proposals...),
		Credentials:      append([]uint16(nil), caps.Credentials...),
	}
	for _, t := range g.advertised {
		if !slices.Contains(out.Extensions, t) {
			out.Extensions = append(out.Extensions, t)
		}
	}
	return out
}

// ExporterPSKSize is the length of a pre-shared key derived by exporter.
const ExporterPSKSize = 32

// SetExporterPSKs registers external pre-shared key ids whose value is not
// stored anywhere: it is MLS-Exporter(label, "", 32) of the epoch a commit
// leaves (RFC 9420 section 8.5). ids maps a psk_id to its exporter label.
// It is not stored: the client sets it on each group it loads.
//
// A commit that names such an id therefore derives its epoch from a value
// every member of the epoch before can compute and nobody else can. A joiner
// cannot compute it, and is handed it by the caller.
func (g *Group) SetExporterPSKs(ids map[string]string) { g.exporterPSKs = ids }

// exporterPSK derives the value of a registered id from the current epoch.
func (g *Group) exporterPSK(id PskID) (psk []byte, registered bool, err error) {
	if schedule.PskType(id.PskType) != schedule.PskTypeExternal {
		return nil, false, nil
	}
	label, ok := g.exporterPSKs[string(id.ID)]
	if !ok {
		return nil, false, nil
	}
	// Not Group.Export: that refuses while a commit is pending, which is
	// exactly when the committer derives this for its own commit.
	if g.epochSecrets == nil || g.epochSecrets.ExporterSecret == nil {
		return nil, true, errors.New("exporter_secret not available")
	}
	psk, err = schedule.Exporter(g.epochSecrets.ExporterSecret, g.cipherSuite, schedule.ExporterLabel(label), nil, ExporterPSKSize)
	return psk, true, err
}

// ProposeExporterPSK stages a PreSharedKey proposal naming a registered id,
// and returns the current epoch and the value the id has in it, for the
// caller to hand to whoever the next commit admits.
func (g *Group) ProposeExporterPSK(pskID []byte) (epoch uint64, psk []byte, err error) {
	if g.state != StateOperational {
		return 0, nil, ErrGroupNotOperational
	}
	nonce := make([]byte, g.cipherSuite.HashLength())
	if _, err := rand.Read(nonce); err != nil {
		return 0, nil, err
	}
	id := PskID{
		PskType: uint8(schedule.PskTypeExternal),
		ID:      append([]byte(nil), pskID...),
		Nonce:   nonce,
	}
	psk, registered, err := g.exporterPSK(id)
	if err != nil {
		return 0, nil, err
	}
	if !registered {
		return 0, nil, ErrInvalidProposal
	}
	g.proposals.AddProposal(&Proposal{
		Type:         ProposalTypePreSharedKey,
		PreSharedKey: &PreSharedKeyProposal{PskType: id.PskType, PskID: id},
	}, g.ownLeafIndex)
	return g.groupContext.Epoch.AsUint64(), psk, nil
}

// DropCachedPsk deletes a pre-shared key from the group's cache. A joiner
// calls it for a key it was handed for its welcome: JoinFromWelcome caches
// what it was given, and this one must not be stored.
func (g *Group) DropCachedPsk(pskID []byte) {
	g.pskMu.Lock()
	defer g.pskMu.Unlock()
	if v, ok := g.cachedPsks[string(pskID)]; ok {
		for i := range v {
			v[i] = 0
		}
		delete(g.cachedPsks, string(pskID))
	}
}
