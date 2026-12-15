package mls

// This file is a Concord-added patch (not part of upstream mls-go).

import (
	"context"
)

// RewriteGroupState loads a group's stored state and saves it again. Loading
// converts a state in an older form (one that still holds the epoch's
// encryption_secret) and saving writes it in the current form, so after this
// the stored state no longer derives what the group has already consumed.
func (c *Client) RewriteGroupState(ctx context.Context, groupID []byte) error {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return err
	}
	return c.persistGroup(ctx, g, entry)
}
