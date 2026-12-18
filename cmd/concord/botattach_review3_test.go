package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A relative CONCORD_HOME (app.DataDir returns it as given) turns the
// identity check off: filepath.Rel cannot relate an absolute path to it.
func TestReview3RelativeHomeSendsKeystore(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Chdir(base)
	if err := os.MkdirAll("bot/mls", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"bot/keystore.json", "bot/mls/state"} {
		if err := os.WriteFile(n, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := openBotFile(filepath.Join(base, n), "bot", base)
		if err == nil {
			_ = f.f.Close()
			t.Errorf("BUG: %s opened for sending with CONCORD_HOME=bot (relative)", n)
		}
	}
}

// A hard link to the keystore outside the data directory is the keystore.
func TestReview3HardlinkSendsKeystore(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(base, "home")
	_ = os.MkdirAll(home, 0o700)
	ks := filepath.Join(home, "keystore.json")
	if err := os.WriteFile(ks, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(base, "notes.json")
	if err := os.Link(ks, out); err != nil {
		t.Skip(err)
	}
	f, err := openBotFile(out, home, base)
	if err == nil {
		_ = f.f.Close()
		t.Errorf("BUG: a hard link to the keystore opened for sending")
	}
}

// The mls folder is identity too, by file identity, and a file the system
// makes up (/proc) is never sent even with the whole disk allowed.
func TestAttachRefusesIdentityLinksAndSystemFiles(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(base, "home")
	_ = os.MkdirAll(filepath.Join(home, "mls", "g"), 0o700)
	st := filepath.Join(home, "mls", "g", "state")
	if err := os.WriteFile(st, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(base, "state.bak")
	if err := os.Link(st, out); err != nil {
		t.Skip(err)
	}
	if f, err := openBotFile(out, home, base); err == nil || !strings.Contains(err.Error(), "identity") {
		if f != nil {
			_ = f.f.Close()
		}
		t.Errorf("a hard link into mls: %v", err)
	}
	for _, p := range []string{"/proc/self/status", "/sys/kernel/mm/transparent_hugepage/enabled"} {
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		if f, err := openBotFile(p, home, "/"); err == nil || !strings.Contains(err.Error(), "system file") {
			if f != nil {
				_ = f.f.Close()
			}
			t.Errorf("%s: %v", p, err)
		}
	}
	// An ordinary file under the root still goes.
	okf := filepath.Join(base, "ok.txt")
	_ = os.WriteFile(okf, []byte("x"), 0o600)
	f, err := openBotFile(okf, home, base)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.f.Close()
}

// An identity file that is a symlink protects its target: sending the file
// it points at is sending the identity.
func TestAttachRefusesTargetOfSymlinkedIdentityFile(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "out")
	for _, d := range []string{filepath.Join(home, "mls"), root} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, link := range map[string]string{"keys.json": filepath.Join(home, "keystore.json"), "group": filepath.Join(home, "mls", "group")} {
		target := filepath.Join(root, name)
		if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Skip(err)
		}
		f, err := openBotFile(target, home, root)
		if err == nil || !strings.Contains(err.Error(), "identity") {
			if f != nil {
				_ = f.f.Close()
			}
			t.Errorf("%s, the target of %s: %v", target, link, err)
		}
	}
}
