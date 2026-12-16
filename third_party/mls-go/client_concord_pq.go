package mls

// This file is a Concord-added patch (not part of upstream mls-go): the
// client half of Concord's post-quantum welcome. docs/POST-QUANTUM.md in the
// Concord tree has the design; group/concord_pq.go the group half.

import (
	"context"
	"encoding/hex"
	"fmt"

	"github.com/thomas-vilte/mls-go/group"
)

// WithAdvertisedExtensions lists extension types in the capabilities of
// every leaf this client makes for itself: in key packages, in groups it
// creates, and in the leaf each of its commits writes.
func WithAdvertisedExtensions(types ...uint16) ClientOption {
	return func(cfg *clientConfig) {
		if cfg != nil {
			cfg.advertised = append(cfg.advertised, types...)
		}
	}
}

// WithExporterPSK registers an external pre-shared key id whose value is an
// exporter value of the epoch a commit leaves (group.SetExporterPSKs).
func WithExporterPSK(pskID []byte, exporterLabel string) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil {
			return
		}
		if cfg.exporterPSKs == nil {
			cfg.exporterPSKs = map[string]string{}
		}
		cfg.exporterPSKs[string(pskID)] = exporterLabel
	}
}

// configureGroup sets, on a group just created, joined or loaded, what the
// stored state does not carry.
func (c *Client) configureGroup(g *group.Group) {
	g.SetAdvertisedExtensions(c.advertised)
	g.SetExporterPSKs(c.exporterPSKs)
}

// JoinOptions is what JoinGroupWith adds to JoinGroupAs.
type JoinOptions struct {
	// ExternalPSK returns, for one of this client's pending key packages, an
	// external pre-shared key the caller was handed for the welcome: its id
	// and value. ok is false when there is none.
	ExternalPSK func(keyPackage []byte) (pskID, psk []byte, ok bool)
	// Check sees the group as joined, with its JoinFacts, before anything is
	// stored. An error refuses the join: no state is created or replaced and
	// the key package stays pending.
	Check func(keyPackage []byte, g *group.Group) error
}

func (jo *JoinOptions) psksFor(keyPackage []byte) map[string][]byte {
	if jo == nil || jo.ExternalPSK == nil {
		return nil
	}
	id, psk, ok := jo.ExternalPSK(keyPackage)
	if !ok {
		return nil
	}
	return map[string][]byte{string(id): psk}
}

// JoinGroupWith is JoinGroupAs with JoinOptions. want may be nil.
func (c *Client) JoinGroupWith(ctx context.Context, welcomeBytes, want []byte, jo JoinOptions) ([]byte, error) {
	return c.joinGroup(ctx, welcomeBytes, want, &jo)
}

// ProposeExporterPSK stages group.ProposeExporterPSK on a group, for the
// next CommitPendingProposals, and returns the epoch and the value named.
func (c *Client) ProposeExporterPSK(ctx context.Context, groupID, pskID []byte) (epoch uint64, psk []byte, err error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return 0, nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return 0, nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return 0, nil, err
	}
	epoch, psk, err = g.ProposeExporterPSK(pskID)
	if err != nil {
		return 0, nil, fmt.Errorf("proposing exporter psk: %w", err)
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return 0, nil, err
	}
	return epoch, psk, nil
}

// CommitCheck sees a group a received commit has just moved, beside the tree
// it moved from, before anything is stored (group.Group.LastCommit has what
// the commit carried). An error refuses the commit: the stored group stays
// at the epoch it was.
type CommitCheck func(before []group.TreeLeaf, g *group.Group) error

// ProcessCommitWith is ProcessCommit with a CommitCheck. It reads private
// commits as well as public ones, and judges the proposals as resolved.
func (c *Client) ProcessCommitWith(ctx context.Context, groupID, commitBytes []byte, check CommitCheck) error {
	return c.processCommit(ctx, groupID, commitBytes, check)
}

// forgetCached drops a cached group that may have moved past what is stored,
// so that the next operation loads it from storage. Caller holds entry.mu.
func (c *Client) forgetCached(entry *groupEntry) {
	if c.cacheStrategy == CacheAlways {
		entry.group = nil
	}
}

// DropPendingKeyPackage forgets a key package made by FreshKeyPackageBytes,
// named by the SHA-256 of its bytes, whose welcome is no longer wanted: a
// welcome for it will not join. A caller that keeps something of its own
// beside each pending key package calls it when it lets that go, so the two
// are dropped together. It does nothing for a key package that is not
// pending.
func (c *Client) DropPendingKeyPackage(sum [32]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.pendingKPs == nil {
		return
	}
	delete(c.pendingKPs, hex.EncodeToString(sum[:]))
}

// PendingAdds returns the group's current epoch and the key package of every
// Add proposal staged on it, as the next CommitPendingProposals would carry
// them. A caller that stages Adds over several calls checks with it that
// nothing moved the group, or cleared a staged Add, in between.
func (c *Client) PendingAdds(ctx context.Context, groupID []byte) (epoch uint64, keyPackages [][]byte, err error) {
	g, unlock, err := c.lockedGroup(ctx, groupID)
	if err != nil {
		return 0, nil, err
	}
	defer unlock()
	for _, sp := range g.StoredProposals() {
		p := sp.Proposal
		if p == nil || p.Type != group.ProposalTypeAdd || p.Add == nil || p.Add.KeyPackage == nil {
			continue
		}
		keyPackages = append(keyPackages, p.Add.KeyPackage.Marshal())
	}
	return g.Epoch().AsUint64(), keyPackages, nil
}
