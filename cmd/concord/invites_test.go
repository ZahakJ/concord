package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/app"
)

// concord invites refuses to open a profile the app has open when there is
// no launch socket to reach it through, and says what to do instead
// (review 28: the CLI beside the GUI).
func TestInvitesRefusesBesideTheApp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONCORD_HOME", dir)
	t.Setenv("CONCORD_PASSPHRASE", "test-pass")
	// No launch socket to go through: a runtime directory of its own, empty
	// (and never this user's real one, where a live app may be listening).
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	ks, err := app.KeystorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ks, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := app.LockProfile(dir) // stands in for the running app
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var out, errb bytes.Buffer
	if code := runInvites([]string{"status", "--guild", "g"}, &out, &errb); code == 0 {
		t.Fatalf("ran beside the app: %s", out.String())
	}
	if !strings.Contains(errb.String(), "Concord is running; use the Migration page, or quit it first") {
		t.Fatalf("the refusal: %q", errb.String())
	}
}
