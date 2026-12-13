//go:build !wails

package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Chrome, Edge and Firefox resolve every *.localhost name to loopback
// themselves. A browser that hands the name to the system resolver instead
// depends on that resolver, and where the system has no rule of its own for
// *.localhost the name goes to the configured DNS server. A hostile one (a
// rogue network, a tampered resolver setting) could answer with its own
// address; its page would then run as Concord's origin and read the key from
// the page's storage. The old IP-literal origin could not be redirected so.
//
// So before serving under a label, the core asks the system resolver for a
// throwaway <random>.localhost (never the real label, which would then reach
// the DNS server). Only loopback answers: serve the label. Any other address:
// serve the IP-literal origin for this run and say why. No answer at all is
// the honest case: a browser that asks the resolver cannot open the page and
// so cannot be misled, and the browsers that resolve the name themselves
// still get the label's protection, so the label is kept and a note logged.
// Windows answers no *.localhost name but localhost itself, and Linux without
// nss-myhostname or systemd-resolved answers none either; refusing the label
// there would give up the protection where Chrome and Firefox users have it.

// lookupSystem asks the resolver the browsers would ask. On Linux that is
// glibc's NSS (getent), which a statically built Go binary does not consult
// by itself: its own resolver reads /etc/hosts and DNS only, and would miss
// nss-myhostname and systemd-resolved, the usual sources of *.localhost.
var lookupSystem = func(ctx context.Context, name string) ([]string, error) {
	if runtime.GOOS == "linux" {
		if path, err := exec.LookPath("getent"); err == nil {
			out, err := exec.CommandContext(ctx, path, "ahosts", name).Output()
			if err != nil {
				return nil, err // exit 2: no such name
			}
			var addrs []string
			sc := bufio.NewScanner(bytes.NewReader(out))
			for sc.Scan() {
				if f := strings.Fields(sc.Text()); len(f) > 0 {
					addrs = append(addrs, f[0])
				}
			}
			return addrs, nil
		}
	}
	return net.DefaultResolver.LookupHost(ctx, name)
}

// localhostVerdict reads the resolver's answer for a throwaway
// <random>.localhost: whether to serve under a label, and what to log.
func localhostVerdict(name string, addrs []string, err error) (labelled bool, note string) {
	if err != nil || len(addrs) == 0 {
		return true, fmt.Sprintf("this system's resolver does not know %s; a browser that asks it (rather than resolving *.localhost itself) will not open the page", name)
	}
	var away []string
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip == nil || !ip.IsLoopback() {
			away = append(away, a)
		}
	}
	if len(away) > 0 {
		return false, fmt.Sprintf("this system resolves %s to %s, not to this computer, so a browser that asks it could be sent elsewhere; serving the page at the IP address for this run", name, strings.Join(away, ", "))
	}
	return true, ""
}

// localhostResolvesHome runs the check, with a deadline: a resolver that
// hangs counts as no answer.
func localhostResolvesHome() (labelled bool, note string) {
	l, err := newLabel()
	if err != nil {
		return true, ""
	}
	name := l + ".localhost"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, err := lookupSystem(ctx, name)
	return localhostVerdict(name, addrs, err)
}
