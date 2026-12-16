package group

// This file is a Concord-added patch (not part of upstream mls-go). It is
// what Concord's post-quantum welcome needs from a group and nothing else:
// see docs/POST-QUANTUM.md and internal/crypto/mls/pq.go in the Concord tree.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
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
// stored anywhere: it is an exporter value of the epoch a commit leaves (RFC
// 9420 section 8.5), with the key packages the commit adds as its context:
//
//	psk = MLS-Exporter(label, AddedKeyPackagesContext(commit), 32)
//
// ids maps a psk_id to its exporter label. It is not stored: the client sets
// it on each group it loads.
//
// A commit that names such an id therefore derives its epoch from a value
// every member of the epoch before can compute and nobody else can. A joiner
// cannot compute it, and is handed it by the caller. Two commits racing from
// the same epoch with different joiners name different values, so a joiner
// of the commit that loses learns nothing about the one that wins.
func (g *Group) SetExporterPSKs(ids map[string]string) { g.exporterPSKs = ids }

// AddedKeyPackagesContext is the exporter context of a registered pre-shared
// key: SHA-256 of each key package an Add proposal in the list carries, as it
// is serialized in the commit, sorted bytewise and concatenated. It is empty
// when nothing is added.
func AddedKeyPackagesContext(proposals []*Proposal) []byte {
	var hs [][]byte
	for _, p := range proposals {
		if p == nil || p.Type != ProposalTypeAdd || p.Add == nil || p.Add.KeyPackage == nil {
			continue
		}
		h := sha256.Sum256(p.Add.KeyPackage.Marshal())
		hs = append(hs, h[:])
	}
	slices.SortFunc(hs, bytes.Compare)
	return bytes.Join(hs, nil)
}

// exporterPSK derives the value of a registered id from the current epoch,
// for a commit of proposals.
func (g *Group) exporterPSK(id PskID, proposals []*Proposal) (psk []byte, registered bool, err error) {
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
	psk, err = schedule.Exporter(g.epochSecrets.ExporterSecret, g.cipherSuite, schedule.ExporterLabel(label),
		AddedKeyPackagesContext(proposals), ExporterPSKSize)
	return psk, true, err
}

// ProposeExporterPSK stages a PreSharedKey proposal naming a registered id,
// and returns the current epoch and the value the id has in it for the Adds
// already staged, for the caller to hand to whoever the next commit admits.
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
	// The value is bound to the Adds staged now, which the next commit
	// carries: the caller stages its Adds first and nothing in between.
	pending := make([]*Proposal, 0, len(g.proposals.Proposals))
	for _, sp := range g.proposals.Proposals {
		pending = append(pending, sp.Proposal)
	}
	psk, registered, err := g.exporterPSK(id, pending)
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

// CommitFacts is what the last commit this group derived an epoch from
// carried, as resolved (by value and by reference, after filtering): kept on
// the Group value only, for a caller to judge before it stores the group.
type CommitFacts struct {
	// PSKs are the pre-shared keys the new epoch was derived with.
	PSKs []PskID
	// AddExtensions is, for each key package added, its leaf's
	// capabilities.extensions list.
	AddExtensions [][]uint16
	// AddSignatureKeys is, for each key package added, its leaf's signature
	// key, in the same order: how a caller tells a leaf an Add brought from
	// one that arrived some other way.
	AddSignatureKeys [][]byte
}

// LastCommit returns the facts of the commit this value last derived an
// epoch from (created or processed here), or nil if there was none.
func (g *Group) LastCommit() *CommitFacts { return g.lastCommit }

// recordCommit notes the facts of a commit about to derive an epoch.
func (g *Group) recordCommit(proposals []*Proposal) {
	f := &CommitFacts{}
	for _, p := range proposals {
		if p == nil {
			continue
		}
		switch {
		case p.Type == ProposalTypePreSharedKey && p.PreSharedKey != nil:
			f.PSKs = append(f.PSKs, p.PreSharedKey.PskID)
		case p.Type == ProposalTypeAdd && p.Add != nil && p.Add.KeyPackage != nil:
			var exts []uint16
			if ln := p.Add.KeyPackage.LeafNode; ln != nil && ln.Capabilities != nil {
				exts = append(exts, ln.Capabilities.Extensions...)
			}
			f.AddExtensions = append(f.AddExtensions, exts)
			var sig []byte
			if ln := p.Add.KeyPackage.LeafNode; ln != nil {
				if len(ln.SignatureKeyBytes) > 0 {
					sig = append(sig, ln.SignatureKeyBytes...)
				} else if ln.SignatureKey != nil {
					sig = treesync.MarshalSignatureKey(ln.SignatureKey)
				}
			}
			f.AddSignatureKeys = append(f.AddSignatureKeys, sig)
		}
	}
	g.lastCommit = f
}
