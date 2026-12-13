//go:build !wails

// Browser-served front end: the default build. It serves the same Svelte UI as
// the Wails desktop app, but over a local HTTP server with no native
// dependencies — so it runs anywhere Go does. The RPC/SSE transport lives in
// httpapi.go (shared with the Wails build); this file just wires it to a
// loopback HTTP listener and opens the browser.
package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"flag"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/ZahakJ/concord/internal/bridge"
	"github.com/ZahakJ/concord/internal/cli"
	"github.com/ZahakJ/concord/internal/httpapi"
)

//go:embed all:frontend/dist
var assets embed.FS

// flavour names this build in --version.
const flavour = "web"

// minPinnedKey is the shortest CONCORD_API_TOKEN accepted, in bytes: what
// /hello answers for (internal/httpapi/hello.go).
const minPinnedKey = 32

// shortPin is why a pinned key is refused, or "" when it is long enough (or
// none is pinned).
func shortPin(token string) string {
	if token == "" || len(token) >= minPinnedKey {
		return ""
	}
	return fmt.Sprintf("CONCORD_API_TOKEN is %d bytes; a pinned key must be at least %d random bytes (head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \\n')", len(token), minPinnedKey)
}

const usage = `Usage: concord [flag]

Starts Concord and opens it in your web browser. The interface is served on a
local address that is printed at startup; the access token itself is never
printed. The browser is opened with a one-time link, and while Concord runs
  curl --unix-socket $XDG_RUNTIME_DIR/concord/launch-<addr>.sock http://launch/url
prints a fresh one-time address to open (http://launch/code prints the code
alone; the startup line names the socket). Without XDG_RUNTIME_DIR there is
no such socket.

Flags:
  --version  print the version and exit
  --help     print this help and exit

Environment:
  CONCORD_WEB_ADDR      address to serve the interface on (default 127.0.0.1:8787);
                        on loopback the page is served at its own address,
                        http://<label>.localhost:<port>/
  CONCORD_WEB_ORIGIN    "ip" to serve the page at http://<CONCORD_WEB_ADDR>/
                        instead (scripts, browsers without .localhost)
  CONCORD_NO_OPEN       set to anything to print the address without opening
                        a browser
  CONCORD_API_TOKEN     use this access token instead of a fresh random one;
                        at least 32 random bytes, or Concord will not start
  CONCORD_WEB_HOSTS     further host names to accept requests for, separated
                        by commas (a LAN or mesh name, a reverse proxy's);
                        "name" for any port, "name:port" for one. Only IP
                        literals and localhost are accepted otherwise
` + appEnvHelp

func main() {
	if done, code := cli.Parse(flag.NewFlagSet("concord", flag.ContinueOnError), os.Args[1:],
		flavour, usage, os.Stdout, os.Stderr); done {
		os.Exit(code)
	}

	addr := os.Getenv("CONCORD_WEB_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8787"
	}

	// Already running on this address: open it and leave. A second click on
	// the launcher used to start a second process, which opened the same
	// data directory and then failed to bind the port. The running one's
	// launch socket hands out a fresh code, and the window opens on that.
	if url, ok := openRunning(os.Getenv("XDG_RUNTIME_DIR"), addr); ok {
		if os.Getenv("CONCORD_NO_OPEN") == "" {
			openBrowserNow(url)
		}
		fmt.Printf("Concord is already running on %s — opened it\n", addr)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Loopback is NOT a trust boundary. Every process on this machine can reach
	// 127.0.0.1, and this RPC surface includes RevealMnemonic — the 24 words
	// that ARE the account. Unauthenticated, any program the user runs could
	// have walked off with the identity, which is not a threat model a
	// key-is-your-account app gets to ignore. So the browser build mints a
	// bearer token exactly like the mobile shells already did. The page gets it
	// by trading a one-time launch code (see below), never from the URL.
	//
	// CONCORD_API_TOKEN pins it instead, which is how the dev scripts and the
	// multi-peer test harness drive the same surface (see CONTRIBUTING.md).
	// There is deliberately no "disable auth" switch: an escape hatch that
	// turns the lock off is the lock nobody notices is off.
	token := os.Getenv("CONCORD_API_TOKEN")
	pinned := token != ""
	// A short pin is a guessable key, and /hello will not answer for one
	// (internal/httpapi/hello.go), so a tab that lost the core could never
	// tell it was back. Refused outright rather than half working.
	if msg := shortPin(token); msg != "" {
		fmt.Fprintln(os.Stderr, "concord:", msg)
		os.Exit(2)
	}
	// A self-update restart (bridge.RestartApp) hands the token the pages
	// already hold to this image, so they reconnect instead of being refused.
	carried, carriedLabel := carriedToken()
	if carried != "" && !pinned {
		token = carried
	}
	if token == "" {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			fmt.Fprintln(os.Stderr, "concord: could not generate an API token:", err)
			os.Exit(1)
		}
		token = hex.EncodeToString(b[:])
	}

	// With a token file the token goes there and nowhere else — in particular
	// not to stdout, which a service manager keeps in a log other users read.
	tokenFile := os.Getenv("CONCORD_API_TOKEN_FILE")

	// Browser build: enforce the cross-origin CSRF guard (trusted=false) and
	// stream events over SSE. The token changes when a launch code is redeemed
	// twice (internal/httpapi/launch.go). Then any device-link offer is
	// cancelled, since whoever held the old token could have opened it, and
	// the token file follows the new token. A pinned token comes back at the
	// next start, so the log says to change the pin.
	b := bridge.New(ctx)
	srv := httpapi.NewWith(b, false, httpapi.WithAuthToken(token),
		httpapi.WithRevoke(func() { _ = b.CancelLinkOffer() }),
		httpapi.WithTokenRotated(func(rotated string) {
			fmt.Fprintln(os.Stderr, "concord: a launch code was redeemed twice; the access token has been changed and any device-link offer cancelled")
			if pinned {
				fmt.Fprintln(os.Stderr, "concord: CONCORD_API_TOKEN is pinned and comes back at the next start; change it")
			}
			if tokenFile != "" {
				if err := writeTokenFile(tokenFile, rotated); err != nil {
					fmt.Fprintln(os.Stderr, "concord: could not rewrite the API token file:", err)
				}
			}
		}))
	srv.WireSSE()
	b.CarryToken = srv.Token
	defer srv.Bridge().Close()

	// The page's own origin, http://<label>.localhost:<port>/
	// (main_web_origin.go), unless CONCORD_WEB_ORIGIN=ip or the address is not
	// loopback.
	labelled := labelledAddr(addr, os.Getenv("CONCORD_WEB_ORIGIN"))
	if labelled {
		// A resolver that sends *.localhost elsewhere (main_web_resolve.go).
		ok, note := localhostResolvesHome()
		if note != "" {
			fmt.Fprintln(os.Stderr, "concord:", note)
		}
		labelled = ok
	}
	var origin *originRun
	if labelled {
		o, err := startOrigin(addr, carriedLabel, carried != "")
		if err != nil {
			fmt.Fprintln(os.Stderr, "concord:", err)
			os.Exit(1)
		}
		origin = o
		b.CarryToken = func() string {
			// The label goes along only when no disk holds it (perLaunch).
			if l := origin.carriedLabel(); l != "" {
				return srv.Token() + "\n" + l
			}
			return srv.Token()
		}
		b.WebAddressPerLaunch = origin.perLaunchSetting
		b.SetWebAddressPerLaunch = origin.setPerLaunch
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", srv.HandleRPC)
	mux.HandleFunc("/events", srv.HandleEvents)
	mux.HandleFunc("/files/ingest", srv.HandleFileIngest)
	mux.HandleFunc("/files/read", srv.HandleFileRead)
	mux.HandleFunc("/launch", srv.HandleLaunch)
	mux.HandleFunc("/hello", srv.HandleHello)
	mux.Handle("/", staticAssets())

	// Clear the parked binary from a completed self-update, if any.
	bridge.CleanupOldBinary()

	httpSrv := &http.Server{Handler: mux}
	go func() {
		<-ctx.Done()
		_ = httpSrv.Close()
	}()

	// The token never leaves this process on its own. What opens the page is a
	// single-use launch code (internal/httpapi/launch.go), which the page
	// trades for the token and then strips from the address bar
	// (frontend/src/main.js). A code is all that reaches the browser's command
	// line, a terminal or a launcher, and it is spent or dead within minutes.
	sock, isSock := socketPath(addr)
	var lns []net.Listener
	hostport := addr // what the page's address names: host:port
	if origin != nil {
		lns, hostport = origin.listeners, origin.hostport
	} else {
		ln, err := listen(addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "concord:", err)
			os.Exit(1)
		}
		lns = []net.Listener{ln}
	}
	// The page's address now: under a label it can change while running.
	pageBase := func() string { return "http://" + hostport }
	if origin != nil {
		pageBase = func() string { return "http://" + origin.host() }
	}
	if tokenFile != "" {
		if err := writeTokenFile(tokenFile, token); err != nil {
			fmt.Fprintln(os.Stderr, "concord: could not write the API token file:", err)
			os.Exit(1)
		}
	}
	// A launcher asks this socket for a fresh code each time it opens the app
	// (`curl --unix-socket <sock> http://launch/code`), so nothing needs to
	// scrape a log for a way in. Without XDG_RUNTIME_DIR (macOS, Windows, a
	// system service, an ssh session without a login manager) there is none,
	// and the window opened at start is the only way in short of a restart or a
	// pinned token.
	launchSock := ""
	if run := os.Getenv("XDG_RUNTIME_DIR"); run != "" && !isSock {
		if p, stopLaunch, err := serveLaunchSocketAt(run, addr, pageBase, srv.MintLaunchCode); err != nil {
			fmt.Fprintln(os.Stderr, "concord: launch socket:", err)
		} else {
			launchSock = p
			srv.SetLaunchCommand("curl --unix-socket " + p + " http://launch/code")
			defer stopLaunch()
		}
	}
	switch {
	case isSock:
		fmt.Printf("Concord is running — unix socket %s\n", sock)
	case tokenFile != "":
		fmt.Printf("Concord is running — http://%s (token in %s)\n", hostport, tokenFile)
	default:
		fmt.Println(startupLine(hostport, launchSock, stdoutIsTerminal(), srv.MintLaunchCode))
	}
	// Unlock from a file when asked: a service then comes up signed in, and
	// stays signed in across a self-update's re-exec (same environment). Runs
	// after the listener is up so the UI can watch it happen; the passphrase
	// and its error text never reach the log, only whether it worked.
	if pf := os.Getenv("CONCORD_PASSPHRASE_FILE"); pf != "" {
		go func() {
			pass, err := readPassphraseFile(pf)
			if err != nil {
				fmt.Fprintln(os.Stderr, "concord: passphrase file:", err)
				return
			}
			if err := srv.Bridge().Login(pass); err != nil {
				fmt.Fprintln(os.Stderr, "concord: unlock from passphrase file failed")
				return
			}
			fmt.Println("concord: unlocked from passphrase file")
		}()
	}
	if os.Getenv("CONCORD_NO_OPEN") == "" && !isSock {
		go openBrowser("http://" + hostport + "/?c=" + srv.MintLaunchCode())
	}
	extra := httpapi.ParseHosts(os.Getenv("CONCORD_WEB_HOSTS"))
	switch {
	case origin != nil:
		// Only the page's own host:port (internal/httpapi/host.go): no IP
		// literal, so a tab on the old origin is told Concord moved.
		srv.SetOwnOrigin("http://"+hostport, extra)
		// A service worker script request means a page that is not Concord's
		// ran at this address (internal/httpapi/host.go): the address and
		// the key it may have read are both replaced.
		rotated := func() {
			h, err := origin.rotate()
			if err != nil {
				fmt.Fprintln(os.Stderr, "concord: could not change the page's address:", err)
			} else {
				srv.SetOwnOrigin("http://"+h, extra)
			}
			srv.RotateToken()
			fmt.Fprintln(os.Stderr, "concord: a service worker was requested at the page's address, which Concord never registers: something else served a page there while Concord was not running. The address and the access token have been changed; open Concord again from your launcher.")
		}
		httpSrv.Handler = httpapi.OriginGuard(origin.host, extra, httpapi.ServiceWorkerGuard(rotated, mux))
	case !isSock:
		// DNS rebinding (internal/httpapi/host.go). The port is the one bound,
		// so CONCORD_WEB_ADDR=127.0.0.1:0 guards the port it was given.
		httpSrv.Handler = httpapi.HostGuard(lns[0].Addr().String(), extra, mux)
	}
	for _, ln := range lns[1:] {
		go func() {
			if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
				fmt.Fprintln(os.Stderr, "concord:", err)
				os.Exit(1)
			}
		}()
	}
	if err := httpSrv.Serve(lns[0]); err != nil && err != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, "concord:", err)
		os.Exit(1)
	}
}

func staticAssets() http.Handler {
	// The PWA manifest's type isn't in Go's builtin table and the host OS's
	// mime database may not know it either (Windows registry, notably) —
	// register it so installability checks see the right Content-Type.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	sub, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		panic(err) // dist is embedded at build time; absence is a build bug
	}
	return http.FileServer(http.FS(sub))
}

// openBrowser opens the app in the default browser (best-effort) so running
// the binary is all a first-time user has to do. Skipped via CONCORD_NO_OPEN=1.
func openBrowser(url string) {
	time.Sleep(300 * time.Millisecond) // let the listener come up
	openBrowserNow(url)
}

// openBrowserNow opens url in the default browser, best-effort.
func openBrowserNow(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		// explorer.exe is the least AV-suspicious way to open a URL on Windows
		// (rundll32 is a common "living-off-the-land" pattern Defender flags).
		cmd = exec.Command("explorer", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

// startupLine is what the binary says once it is listening. Under a service
// manager that line is kept in a log any process of this user can read, so
// off a terminal it names only the address. On a terminal (a headless box run
// by hand with CONCORD_NO_OPEN, say) it carries a launch code: the person
// reading it is the one who started the process, and the code is single use.
// Either way it says how to get another code when there is a launch socket.
func startupLine(addr, launchSock string, terminal bool, mint func() string) string {
	more := ""
	if launchSock != "" {
		more = "curl --unix-socket " + launchSock + " http://launch/code prints a code for http://" + addr + "/?c=<code>"
	}
	if !terminal {
		if more == "" {
			return "Concord is running — http://" + addr + " (open it from the window it opened)"
		}
		return "Concord is running — http://" + addr + " (open it from the window it opened; " + more + ")"
	}
	if more == "" {
		return "Concord is running — http://" + addr + "/?c=" + mint() + "  (one use, 2 minutes)"
	}
	return "Concord is running — http://" + addr + "/?c=" + mint() + "  (one use, 2 minutes; " + more + ")"
}

func stdoutIsTerminal() bool {
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
