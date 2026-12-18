//go:build !wails

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The desktop app with a concord://join link, end to end (PERSONAL-INVITES
// 4.3, review 31 L1). The Wails build is the one the installers register for
// the scheme, so this builds it and runs it in a home of its own, on a
// virtual display and a private session bus, never the desktop of whoever
// runs the tests:
//
//   - a copy is running; the OS starts a second with the link alone; the
//     second hands it over and exits, and the running copy holds it;
//   - a second copy given the link and --uninstall is refused, uninstalls
//     nothing and hands nothing over;
//   - nothing running, a copy started with the link holds it from the start.
//
// It needs webkit2gtk-4.1, Xvfb and dbus-run-session, and builds the GUI
// binary, so it runs only with CONCORD_DESKTOP_E2E=1.
func TestDesktopJoinLinkEndToEnd(t *testing.T) {
	if os.Getenv("CONCORD_DESKTOP_E2E") != "1" {
		t.Skip("set CONCORD_DESKTOP_E2E=1 to build and run the desktop app")
	}
	for _, tool := range []string{"xvfb-run", "dbus-run-session", "dbus-send"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	dataHome := filepath.Join(home, ".local", "share")
	profile := filepath.Join(root, "profile")
	run := filepath.Join(root, "run")
	for _, d := range []string{dataHome, profile, run} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Built where the installer would put it, so it runs in place rather
	// than copying itself and starting the copy.
	bin := filepath.Join(dataHome, "concord", "concord")
	build := exec.Command("go", "build", "-tags", "wails desktop production webkit2_41", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the desktop app: %v\n%s", err, out)
	}

	t.Setenv("CONCORD_HOME", profile)
	id := strings.NewReplacer("-", "_", ".", "_").Replace(desktopInstanceID(profile))
	busName := "org.wails_app_" + id + ".SingleInstance"
	link := "concord://join?c=" + landingCode

	script := `set -u
wait_bus() {
  for i in $(seq 1 120); do
    dbus-send --session --print-reply --dest=org.freedesktop.DBus /org/freedesktop/DBus \
      org.freedesktop.DBus.NameHasOwner string:"$BUS" 2>/dev/null | grep -q true && return 0
    sleep 0.5
  done
  echo "the first copy never took the bus name" >&2; return 1
}
"$BIN" > a.log 2>&1 &
A=$!
wait_bus || exit 3
"$BIN" "$LINK" > b.log 2>&1; echo $? > b.status
"$BIN" "$LINK\"" --uninstall > c.log 2>&1; echo $? > c.status
sleep 2
kill $A; wait $A 2>/dev/null
"$BIN" "$LINK" > d.log 2>&1 &
D=$!
wait_bus || exit 4
sleep 2
kill $D; wait $D 2>/dev/null
exit 0
`
	if err := os.WriteFile(filepath.Join(root, "run.sh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("dbus-run-session", "--", "xvfb-run", "-a", "sh", filepath.Join(root, "run.sh"))
	cmd.Dir = root
	cmd.Env = append(os.Environ(),
		"HOME="+home, "XDG_DATA_HOME="+dataHome, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"), "XDG_RUNTIME_DIR="+run,
		"CONCORD_HOME="+profile, "CONCORD_DISABLE_MDNS=1", "CONCORD_BOOTSTRAP=",
		// No GIO virtual file systems or accessibility bus in the private
		// session: they outlive the run and leave a FUSE mount behind.
		"GIO_USE_VFS=local", "GVFS_DISABLE_FUSE=1", "NO_AT_BRIDGE=1",
		"WAYLAND_DISPLAY=", "BIN="+bin, "LINK="+link, "BUS="+busName,
	)
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the run: %v\n%s", err, readAll(root, "a.log", "b.log", "c.log", "d.log"))
		}
	case <-time.After(4 * time.Minute):
		_ = cmd.Process.Kill()
		t.Fatalf("the run did not finish\n%s", readAll(root, "a.log", "b.log", "c.log", "d.log"))
	}

	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(root, name))
		return string(b)
	}
	a := read("a.log")
	if n := strings.Count(a, "holding a join link from a second launch"); n != 1 {
		t.Errorf("the running copy held %d links from second launches, want 1 (the link alone, not the one with --uninstall):\n%s", n, a)
	}
	if strings.Contains(a+read("b.log")+read("d.log"), landingCode[:24]) {
		t.Error("a log line carries the invite's code")
	}
	if s := strings.TrimSpace(read("c.status")); s != "2" {
		t.Errorf("a link with --uninstall exited %s, want 2 (refused):\n%s", s, read("c.log"))
	}
	if _, err := os.Stat(bin); err != nil {
		t.Errorf("the refused launch uninstalled the app: %v", err)
	}
	if !strings.Contains(read("d.log"), "holding a join link from this launch") {
		t.Errorf("a cold start with the link did not hold it:\n%s", read("d.log"))
	}
}

func readAll(dir string, names ...string) string {
	var sb strings.Builder
	for _, n := range names {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		sb.WriteString("--- " + n + "\n" + string(b) + "\n")
	}
	return sb.String()
}

// landingCode is the personal invite the landing page's test decodes
// (internal/app/pinvite_landing_test.go).
const landingCode = "CP1AQEGah8AwP_uB0JlbnplbmUBJgAkCAESIMKXFPlO7M_w7BMi4Pmg-mdT1Hs1YPNPIqRlXAIMZvs3AQEIBH8AAAEGuiwBATEEfwAAAQa6LaUDJgAkCAESIMKXFPlO7M_w7BMi4Pmg-mdT1Hs1YPNPIqRlXAIMZvs3AAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fgMOl2gY"
