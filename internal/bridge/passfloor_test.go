package bridge

import (
	"context"
	"testing"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// A new account needs a passphrase of MinNewPassphrase characters; nothing
// is created under a shorter one. An account made before the floor keeps
// opening with the short passphrase it has.
func TestNewAccountPassphraseFloor(t *testing.T) {
	t.Setenv("CONCORD_HOME", t.TempDir())
	t.Setenv("CONCORD_DISABLE_MDNS", "1")
	t.Setenv("CONCORD_BOOTSTRAP", "")
	b := New(context.Background())
	t.Cleanup(b.Close)
	if code, _ := codeOf(b.Login("abc")); code != CodePassphraseShort {
		t.Fatalf("a 3-character passphrase made an account (code %q)", code)
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		t.Fatal(err)
	}
	if appsvc.HasIdentity(dir) {
		t.Fatal("a keystore was written under the refused passphrase")
	}
	// An older account with a short passphrase, made below the bridge.
	svc, err := appsvc.Start(context.Background(), appsvc.Config{DataDir: dir, Passphrase: "abc", DisableMDNS: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.Close()
	if err := b.Login("abc"); err != nil {
		t.Fatalf("an existing account's short passphrase no longer opens it: %v", err)
	}
}
