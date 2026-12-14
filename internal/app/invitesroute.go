package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"

	"github.com/ZahakJ/concord/internal/identity"
)

// The key that proves to a running app that the concord command opened the
// keystore (internal/invitesrpc). Both sides derive it from the account's
// seed: the app from its unlocked identity, the command from the keystore
// it opened with the passphrase, which so never leaves the command.
const invitesRouteLabel = "concord invites route key v1"

func invitesRouteKey(id *identity.Identity) []byte {
	m := hmac.New(sha256.New, id.Seed())
	m.Write([]byte(invitesRouteLabel))
	return m.Sum(nil)
}

// InvitesRouteKey is the unlocked identity's route key.
func (s *Service) InvitesRouteKey() []byte {
	if s.id == nil {
		return nil
	}
	return invitesRouteKey(s.id)
}

// ErrWrongPassphrase: the keystore did not open with the passphrase given.
var ErrWrongPassphrase = errors.New("wrong passphrase")

// InvitesRouteKeyFromKeystore opens the keystore in dataDir with passphrase
// and returns its route key.
func InvitesRouteKeyFromKeystore(dataDir, passphrase string) ([]byte, error) {
	id, err := identity.LoadKeystore(keystorePathIn(dataDir), passphrase)
	if errors.Is(err, identity.ErrWrongPassphrase) {
		return nil, ErrWrongPassphrase
	}
	if err != nil {
		return nil, err
	}
	return invitesRouteKey(id), nil
}
