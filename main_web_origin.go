//go:build !wails

// The browser build's own origin.
//
// The interface used to live at http://127.0.0.1:8787: a fixed, public origin
// that any local process may bind while Concord is not running. Whatever
// holds the port then owns the origin: its storage (the key), the lazy code
// of tabs left open, even a service worker that outlives it. So the build
// now serves on http://<label>.localhost:<port>/, where label is 128 random
// bits. Browsers resolve every *.localhost name to loopback themselves
// (RFC 6761, the WHATWG URL standard's "potentially trustworthy" rule), so no
// DNS is involved (main_web_resolve.go covers browsers that ask the system
// anyway), and the origin is a secure context like 127.0.0.1 was. A squatter
// on the port can no longer name the origin in advance. OriginGuard refuses
// any other Host, which also ends DNS rebinding.
//
// The label is secret only until a request carries it to whatever holds the
// port. A tab left open while Concord is down asks /hello for about 15
// seconds and then stops (frontend/src/lib/api.js), but a reload, or a
// bookmark of the address, while a squatter holds the port tells it the
// label, and with a label kept per install the squatter can then serve its
// own page on Concord's origin and register a service worker there that is
// waiting for the next start. ServiceWorkerGuard (internal/httpapi/host.go)
// catches the worker when the browser next checks it against the real core,
// and the label and key are then replaced. "New address every launch" is the
// complete protection: a label learnt that way dies with its run.
//
// The label is kept per install in <data dir>/web-origin.json (0600), so
// browser state tied to the origin (permissions, settings in localStorage)
// survives a restart. "New address every launch" (perLaunch) draws a fresh
// label at each start instead, for machines shared with other users, who can
// read the browser's command line when the launcher opens it, and for anyone
// who wants the label to die with each run. The port is
// recorded there too: the origin includes it, and when the configured port
// is held by something else at start, a free one is picked and kept.
//
// CONCORD_WEB_ORIGIN=ip keeps the old IP-literal origin (dev scripts that
// curl the port, headless setups); so does a non-loopback CONCORD_WEB_ADDR,
// which other machines could not resolve as *.localhost anyway.
package main

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZahakJ/concord/internal/app"
)

const originFile = "web-origin.json"

// webOrigin is what web-origin.json holds.
type webOrigin struct {
	Label     string `json:"label,omitempty"`
	PerLaunch bool   `json:"perLaunch,omitempty"`
	Port      int    `json:"port,omitempty"`
}

var labelEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// newLabel is 128 random bits as 26 lowercase base32 characters: a valid
// DNS label (letters and 2-7), and short of the 63-byte limit.
func newLabel() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	s := labelEncoding.EncodeToString(b[:])
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return string(out), nil
}

// validLabel reports whether s has the shape newLabel makes.
func validLabel(s string) bool {
	if len(s) != 26 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return false
		}
	}
	// The last character carries the last 3 of the 128 bits and 2 zero bits
	// of padding: only a, e, i, m, q, u, y and 4 can end an encoding of 16
	// bytes, so each label has one spelling.
	return strings.IndexByte("aeimquy4", s[25]) >= 0
}

// readOrigin reads web-origin.json from dir. A file that is missing, not a
// regular file this user alone may read and write, or not of the right
// shape, reads as empty (a fresh label is drawn and the file rewritten): the
// label is only worth anything while nobody else can read it. Where mode bits
// mean nothing (Windows, where Go reports 0666 for every writable file and
// ownedBy cannot tell), the mode is not checked, or the label would never be
// kept; the file is in the user's own profile there.
func readOrigin(dir string) webOrigin {
	p := filepath.Join(dir, originFile)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || modeChecked && fi.Mode().Perm()&0o077 != 0 || !ownedBy(fi, os.Getuid()) || fi.Size() > 4096 {
		return webOrigin{}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return webOrigin{}
	}
	var o webOrigin
	if json.Unmarshal(b, &o) != nil {
		return webOrigin{}
	}
	if !validLabel(o.Label) {
		o.Label = ""
	}
	if o.Port < 1 || o.Port > 65535 {
		o.Port = 0
	}
	return o
}

// writeOrigin replaces web-origin.json in dir, 0600, through a rename.
func writeOrigin(dir string, o webOrigin) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return writeTokenFile(filepath.Join(dir, originFile), string(b))
}

// pickLabel returns the label to serve under this run and what to keep on
// disk: the kept one, unless there is none or every launch gets a new one.
func pickLabel(o webOrigin) (label string, keep webOrigin, err error) {
	keep = o
	if o.Label != "" && !o.PerLaunch {
		return o.Label, keep, nil
	}
	label, err = newLabel()
	if err != nil {
		return "", keep, err
	}
	if o.PerLaunch {
		keep.Label = "" // nothing on disk names this run's origin
	} else {
		keep.Label = label
	}
	return label, keep, nil
}

// labelledAddr reports whether addr (CONCORD_WEB_ADDR) is served under a
// label: a loopback TCP address, unless CONCORD_WEB_ORIGIN=ip.
func labelledAddr(addr, mode string) bool {
	if mode == "ip" {
		return false
	}
	if _, isSock := socketPath(addr); isSock {
		return false
	}
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(h)
	return h == "localhost" || ip != nil && ip.IsLoopback()
}

// listenLoopback binds port on 127.0.0.1 and, where the machine has IPv6, on
// [::1] too. Browsers resolve <label>.localhost to both, and may try ::1
// first: left free, it would be a second door to the same origin that any
// process could take while Concord holds only the IPv4 one, and be handed
// the key in the first request. A port that either family has taken is
// taken. Port 0 picks one free on both.
func listenLoopback(port int) ([]net.Listener, int, error) {
	for attempt := 0; attempt < 20; attempt++ {
		ln4, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return nil, 0, err
		}
		got := ln4.Addr().(*net.TCPAddr).Port
		ln6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(got)))
		if err == nil {
			return []net.Listener{ln4, ln6}, got, nil
		}
		if noIPv6(err) {
			return []net.Listener{ln4}, got, nil
		}
		ln4.Close()
		if port != 0 {
			return nil, 0, fmt.Errorf("[::1]:%d: %w", got, err)
		}
		// A random port free on IPv4 but taken on IPv6: draw another.
	}
	return nil, 0, errors.New("no port free on both 127.0.0.1 and ::1")
}

// noIPv6: binding ::1 failed because the machine has no IPv6 loopback, not
// because the port is taken.
func noIPv6(err error) bool {
	return errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPROTONOSUPPORT)
}

// originRun is this run's origin: where the page is served and how.
type originRun struct {
	dir       string
	listeners []net.Listener

	mu        sync.Mutex
	label     string
	hostport  string // <label>.localhost:<port>
	perLaunch bool   // the label is on no disk (a restart carries it)
}

// startOrigin picks the label and port for this run and binds them. The port
// tried first is the one recorded (a fallback kept from an earlier start, so
// the origin, and with it the browser's storage, stays the same), then the
// configured one, then any free one, which is recorded. restart: a
// self-update re-exec, whose predecessor may hold the port for a moment.
func startOrigin(addr, carriedLabel string, restart bool) (*originRun, error) {
	dir, err := app.DataDir()
	if err != nil {
		return nil, err
	}
	o := readOrigin(dir)
	label, keep := carriedLabel, o
	if label == "" || !o.PerLaunch {
		if label, keep, err = pickLabel(o); err != nil {
			return nil, err
		}
	}
	_, ps, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	configured, err := strconv.Atoi(ps)
	if err != nil {
		return nil, fmt.Errorf("bad port in %q", addr)
	}
	var candidates []int
	if o.Port != 0 && o.Port != configured {
		candidates = append(candidates, o.Port)
	}
	candidates = append(candidates, configured)
	var lns []net.Listener
	port := 0
	for _, want := range candidates {
		for try := 0; ; try++ {
			if lns, port, err = listenLoopback(want); err == nil || !restart || try >= 25 {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if err == nil {
			break
		}
		fmt.Fprintf(os.Stderr, "concord: port %d is taken (%v)\n", want, err)
	}
	if err != nil {
		if lns, port, err = listenLoopback(0); err != nil {
			return nil, err
		}
		fmt.Fprintf(os.Stderr, "concord: serving on port %d instead, and keeping it\n", port)
	}
	keep.Port = 0
	if port != configured {
		keep.Port = port
	}
	if keep != o {
		if err := writeOrigin(dir, keep); err != nil {
			for _, ln := range lns {
				ln.Close()
			}
			return nil, fmt.Errorf("could not record the page's address: %w", err)
		}
	}
	return &originRun{
		dir:       dir,
		label:     label,
		hostport:  label + ".localhost:" + strconv.Itoa(port),
		listeners: lns,
		perLaunch: keep.PerLaunch,
	}, nil
}

// host is the page's host:port now.
func (r *originRun) host() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hostport
}

// carriedLabel is the label a self-update restart must be handed: the
// current one when no disk holds it (perLaunch), else none.
func (r *originRun) carriedLabel() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.perLaunch {
		return r.label
	}
	return ""
}

// rotate draws a new label on the same port and returns the new host:port.
// Kept per install, the new label replaces the old one on disk.
func (r *originRun) rotate() (string, error) {
	label, err := newLabel()
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, port, _ := net.SplitHostPort(r.hostport)
	if !r.perLaunch {
		o := readOrigin(r.dir)
		o.Label = label
		if err := writeOrigin(r.dir, o); err != nil {
			return "", err
		}
	}
	r.label = label
	r.hostport = label + ".localhost:" + port
	return r.hostport, nil
}

// perLaunchSetting reports the "new address every launch" setting.
func (r *originRun) perLaunchSetting() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.perLaunch
}

// setPerLaunch changes it, from the next start. Turned off, the address in
// use now is kept, so open pages and the browser's storage carry on; turned
// on, it is taken off the disk, and the next start draws a new one.
func (r *originRun) setPerLaunch(on bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	o := readOrigin(r.dir)
	o.PerLaunch = on
	o.Label = ""
	if !on {
		o.Label = r.label
	}
	if err := writeOrigin(r.dir, o); err != nil {
		return err
	}
	r.perLaunch = on
	return nil
}
