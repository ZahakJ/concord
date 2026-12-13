//go:build !wails

package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A label is 128 random bits as 26 lowercase base32 characters, a valid DNS
// label, and validLabel accepts exactly that shape.
func TestOriginLabelShape(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		l, err := newLabel()
		if err != nil {
			t.Fatal(err)
		}
		if !validLabel(l) {
			t.Fatalf("newLabel made %q, which validLabel refuses", l)
		}
		if seen[l] {
			t.Fatalf("label %q drawn twice", l)
		}
		seen[l] = true
	}
	good, _ := newLabel()
	for _, bad := range []string{
		"", "abc", strings.ToUpper(good), good + "a", good[:25],
		good[:25] + "1", good[:25] + "-", "x" + good[1:25] + "b", // b cannot end 16 bytes
		"../" + good[3:], good[:12] + "." + good[13:],
	} {
		if validLabel(bad) {
			t.Errorf("validLabel(%q) = true", bad)
		}
	}
}

// web-origin.json is trusted only as a regular file of this user's, mode
// 0600, of the right shape; anything else reads as empty, and a fresh label
// is drawn.
func TestOriginFileIsCheckedBeforeUse(t *testing.T) {
	dir := t.TempDir()
	label, _ := newLabel()
	if err := writeOrigin(dir, webOrigin{Label: label, Port: 9000}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, originFile)
	if fi, _ := os.Stat(p); modeChecked && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}
	if o := readOrigin(dir); o.Label != label || o.Port != 9000 {
		t.Fatalf("read back %+v", o)
	}
	_ = os.Chmod(p, 0o644)
	if o := readOrigin(dir); modeChecked && o.Label != "" {
		t.Error("a file others can read was trusted")
	} else if !modeChecked && o.Label != label {
		t.Error("the label was not kept where the mode means nothing")
	}
	_ = os.Chmod(p, 0o600)
	_ = os.WriteFile(p, []byte(`{"label":"NOT-A-LABEL","port":70000}`), 0o600)
	if o := readOrigin(dir); o.Label != "" || o.Port != 0 {
		t.Errorf("a malformed file was taken: %+v", o)
	}
	other := filepath.Join(t.TempDir(), "elsewhere.json")
	_ = os.WriteFile(other, []byte(`{"label":"`+label+`"}`), 0o600)
	_ = os.Remove(p)
	_ = os.Symlink(other, p)
	if o := readOrigin(dir); o.Label != "" {
		t.Error("a symlink was followed")
	}
}

// Per install the label is kept; with a new address every launch it is drawn
// each time and kept on no disk.
func TestOriginLabelLifetime(t *testing.T) {
	l1, keep, _ := pickLabel(webOrigin{})
	if keep.Label != l1 {
		t.Fatal("a first label was not kept")
	}
	l2, _, _ := pickLabel(keep)
	if l2 != l1 {
		t.Fatal("a kept label was not reused")
	}
	l3, keep3, _ := pickLabel(webOrigin{Label: l1, PerLaunch: true})
	if l3 == l1 || keep3.Label != "" || !keep3.PerLaunch {
		t.Fatalf("per launch: label %q (was %q), kept %+v", l3, l1, keep3)
	}
}

func TestOriginOnlyOnLoopback(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8787": true, "[::1]:8787": true, "localhost:8787": true,
		"0.0.0.0:8787": false, "192.168.1.5:8787": false, "unix:/run/c.sock": false,
	} {
		if got := labelledAddr(addr, ""); got != want {
			t.Errorf("labelledAddr(%q) = %v", addr, got)
		}
	}
	if labelledAddr("127.0.0.1:8787", "ip") {
		t.Error("CONCORD_WEB_ORIGIN=ip still labelled")
	}
}

// Both loopback families are bound, and a port another process holds on
// either one counts as taken.
func TestListenLoopbackHoldsBothFamilies(t *testing.T) {
	lns, port, err := listenLoopback(0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, ln := range lns {
			ln.Close()
		}
	}()
	if len(lns) == 2 {
		if _, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port))); err == nil {
			t.Error("[::1] was left free for anyone to take")
		}
	}
	if _, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
		t.Error("127.0.0.1 was left free")
	}

	// A squatter on [::1] alone: the port is taken.
	sq, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback here")
	}
	defer sq.Close()
	p := sq.Addr().(*net.TCPAddr).Port
	if lns2, _, err := listenLoopback(p); err == nil {
		for _, ln := range lns2 {
			ln.Close()
		}
		t.Fatal("bound a port whose [::1] side another process holds")
	}
}

// A configured port someone else holds: another is taken and recorded, and
// the next start goes back to it, so the origin stays the same.
func TestOriginFallsBackToAFreePortAndKeepsIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONCORD_HOME", home)
	sq, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sq.Close()
	taken := sq.Addr().(*net.TCPAddr).Port
	addr := "127.0.0.1:" + strconv.Itoa(taken)
	r, err := startOrigin(addr, "", false)
	if err != nil {
		t.Fatal(err)
	}
	_, ps, _ := net.SplitHostPort(r.hostport)
	if ps == strconv.Itoa(taken) {
		t.Fatal("served on the taken port")
	}
	if !strings.HasPrefix(r.hostport, r.label+".localhost:") || !validLabel(r.label) {
		t.Fatalf("hostport %q", r.hostport)
	}
	o := readOrigin(home)
	if o.Label != r.label || strconv.Itoa(o.Port) != ps {
		t.Fatalf("recorded %+v for %s", o, r.hostport)
	}
	for _, ln := range r.listeners {
		ln.Close()
	}
	r2, err := startOrigin(addr, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, ln := range r2.listeners {
			ln.Close()
		}
	}()
	if r2.hostport != r.hostport {
		t.Errorf("second start at %s, first at %s", r2.hostport, r.hostport)
	}
}

// The setting: on, the label leaves the disk and a restart carries it; off,
// the address in use is kept.
func TestOriginPerLaunchSetting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONCORD_HOME", home)
	r, err := startOrigin("127.0.0.1:0", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, ln := range r.listeners {
		ln.Close()
	}
	if err := r.setPerLaunch(true); err != nil {
		t.Fatal(err)
	}
	if o := readOrigin(home); o.Label != "" || !o.PerLaunch || !r.perLaunchSetting() {
		t.Fatalf("on: %+v", o)
	}
	// A restart carries this run's label; a fresh start draws another.
	rr, err := startOrigin("127.0.0.1:0", r.label, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, ln := range rr.listeners {
		ln.Close()
	}
	if rr.label != r.label {
		t.Error("a restart did not keep the carried label")
	}
	fresh, err := startOrigin("127.0.0.1:0", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, ln := range fresh.listeners {
		ln.Close()
	}
	if fresh.label == r.label {
		t.Error("per launch, a new start reused the label")
	}
	if err := fresh.setPerLaunch(false); err != nil {
		t.Fatal(err)
	}
	if o := readOrigin(home); o.Label != fresh.label || o.PerLaunch {
		t.Fatalf("off: %+v", o)
	}
}

// rotate draws a new label on the same port. Kept per install, the new label
// is what the next start uses; per launch, nothing reaches the disk and a
// restart is handed the new one (carriedLabel).
func TestOriginRotate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONCORD_HOME", home)
	r, err := startOrigin("127.0.0.1:0", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, ln := range r.listeners {
		ln.Close()
	}
	old, oldHost := r.label, r.host()
	_, port, _ := net.SplitHostPort(oldHost)
	h, err := r.rotate()
	if err != nil {
		t.Fatal(err)
	}
	if h == oldHost || h != r.host() || !strings.HasSuffix(h, ".localhost:"+port) || r.label == old || !validLabel(r.label) {
		t.Fatalf("rotated %s to %s (label %q)", oldHost, h, r.label)
	}
	if o := readOrigin(home); o.Label != r.label {
		t.Errorf("per install, the file kept %q", o.Label)
	}
	if r.carriedLabel() != "" {
		t.Error("per install, a restart was handed the label")
	}
	if err := r.setPerLaunch(true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rotate(); err != nil {
		t.Fatal(err)
	}
	if o := readOrigin(home); o.Label != "" {
		t.Errorf("per launch, the rotated label reached the disk: %+v", o)
	}
	if r.carriedLabel() != r.label {
		t.Error("per launch, a restart would not be handed the new label")
	}
}

// What the system resolver says about a throwaway *.localhost decides the
// origin: loopback only keeps the label, any other address gives it up, and
// no answer keeps it (main_web_resolve.go).
func TestLocalhostVerdict(t *testing.T) {
	for _, c := range []struct {
		addrs    []string
		err      error
		labelled bool
		quiet    bool
	}{
		{[]string{"127.0.0.1", "::1"}, nil, true, true},
		{[]string{"127.0.1.1"}, nil, true, true},
		{[]string{"::1", "203.0.113.9"}, nil, false, false},
		{[]string{"192.168.1.5"}, nil, false, false},
		{[]string{"not-an-ip"}, nil, false, false},
		{nil, errors.New("no such host"), true, false},
		{nil, nil, true, false},
	} {
		labelled, note := localhostVerdict("x.localhost", c.addrs, c.err)
		if labelled != c.labelled || (note == "") != c.quiet {
			t.Errorf("%v %v: labelled %v, note %q", c.addrs, c.err, labelled, note)
		}
	}
}

// What a launch socket may hand a launcher to open.
func TestLaunchURLShape(t *testing.T) {
	label, _ := newLabel()
	code := strings.Repeat("ab", 16)
	for u, want := range map[string]bool{
		"http://" + label + ".localhost:8787/?c=" + code:        true,
		"http://" + label + ".localhost:51234/?c=" + code:       true,
		"http://127.0.0.1:8787/?c=" + code:                      true, // the IP-literal origin, = addr
		"http://127.0.0.1:9999/?c=" + code:                      false,
		"https://" + label + ".localhost:8787/?c=" + code:       false,
		"http://" + label + ".localhost:8787/?c=" + code + "x":  false,
		"http://" + label + ".evil.example:8787/?c=" + code:     false,
		"http://evil.example/?c=" + code:                        false,
		"http://NOTALABEL.localhost:8787/?c=" + code:            false,
		"http://" + label + ".localhost:0/?c=" + code:           false,
		"http://" + label + ".localhost:08787/?c=" + code:       false,
		"http://" + label + ".localhost/?c=" + code:             false,
		"javascript:alert(1)//http://127.0.0.1:8787/?c=" + code: false,
		"http://" + label + ".localhost:8787/x?c=" + code:       false,
	} {
		if got := launchURLOK(u, "127.0.0.1:8787"); got != want {
			t.Errorf("launchURLOK(%q) = %v", u, got)
		}
	}
}
