package app

// Hooks for the external tests in this directory (package app_test), which
// drive the bridge views over a real Service and need to put it into states
// the public API reaches only through other peers.

// RecordContactForTest records a sighting the way rememberPeer does once a
// peer has been judged known: one row per device, keyed by its peer ID.
func RecordContactForTest(s *Service, peerID, fingerprint string) error {
	return s.store.RecordContact(peerID, fingerprint)
}

// DropDMInvitesForTest forgets every pending invite of a DM, the state a 1:1
// is in once the invite is no longer outstanding and nobody else holds a seat
// in its group.
func DropDMInvitesForTest(s *Service, guildID string) {
	s.dmInviteMu.Lock()
	delete(s.pendingDMInvites, guildID)
	s.dmInviteMu.Unlock()
}
