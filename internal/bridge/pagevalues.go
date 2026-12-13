package bridge

// The page's storage, moved behind the bridge (docs/PERSONAL-INVITES.md 12.5,
// stage S1). Nothing of an account's lives in the browser's storage any more:
// drafts, failed sends and settings are read from and written to the
// account's sealed store, and only an unlocked session can reach them.

// PageValues returns every value the page keeps for the unlocked account.
func (b *Bridge) PageValues() (map[string]string, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.PageValues()
}

// WritePageValues sets and deletes page values in one batch.
func (b *Bridge) WritePageValues(set map[string]string, del []string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.WritePageValues(set, del)
}

// PageKey returns the key the page seals its IndexedDB records under.
func (b *Bridge) PageKey() ([]byte, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.PageKey()
}

// HoldLinkCode keeps a device-link code that arrived by deep link before the
// login screen could take it (lib/deeplink.js). It lives in this process's
// memory only: never in the page's storage, never on disk. An empty code
// clears it.
func (b *Bridge) HoldLinkCode(code string) {
	if len(code) > 4096 {
		return
	}
	b.mu.Lock()
	b.heldLinkCode = code
	b.mu.Unlock()
}

// TakeLinkCode hands the held device-link code over once, and forgets it.
func (b *Bridge) TakeLinkCode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.heldLinkCode
	b.heldLinkCode = ""
	return c
}
