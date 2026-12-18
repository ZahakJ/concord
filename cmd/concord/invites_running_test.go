//go:build unix

package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/invitesrpc"
	"github.com/ZahakJ/concord/internal/launchsock"
)

// runningApp starts a service on dir, as the app would, and serves its
// launch socket's invites route on addr under a private runtime directory.
func runningApp(t *testing.T, dir, addr string) *app.Service {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	svc, err := app.Start(ctx, app.Config{DataDir: dir, Passphrase: "test-pass", DisableMDNS: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	run, err := os.MkdirTemp("", "lr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	if err := os.Chmod(run, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("CONCORD_WEB_ADDR", addr)
	sockDir := filepath.Join(run, "concord")
	if err := os.Mkdir(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(sockDir, "launch-"+launchsock.AddrName(addr)+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(invitesrpc.Path, &invitesrpc.Server{
		DataDir: dir,
		Backend: func() (invitesrpc.Backend, error) { return svc, nil },
		Key:     func() ([]byte, error) { return svc.InvitesRouteKey(), nil },
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return svc
}

// With the app running and holding the profile, concord invites goes
// through it instead of refusing (PERSONAL-INVITES 9.3, S8).
func TestInvitesGoThroughTheRunningApp(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real peer")
	}
	dir := t.TempDir()
	t.Setenv("CONCORD_HOME", dir)
	t.Setenv("CONCORD_PASSPHRASE", "test-pass")
	svc := runningApp(t, dir, "127.0.0.1:18787")
	g, err := svc.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := runInvites([]string{"status", "--guild", "Benzene"}, &out, &errb); code != 0 {
		t.Fatalf("status beside the running app: exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "DISCORD") {
		t.Fatalf("status output: %q", out.String())
	}

	// The passphrase is still the command's to give, and it opens the
	// keystore on the command's side.
	t.Setenv("CONCORD_PASSPHRASE", "not-it")
	out.Reset()
	errb.Reset()
	if code := runInvites([]string{"status", "--guild", g.ID}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "wrong passphrase") {
		t.Fatalf("a wrong passphrase: exit %d, %q", code, errb.String())
	}

	// A command for another profile is not served by this app.
	other := t.TempDir()
	t.Setenv("CONCORD_HOME", other)
	t.Setenv("CONCORD_PASSPHRASE", "test-pass")
	// A real profile of its own there, so the command opens its keystore.
	o, err := app.Start(context.Background(), app.Config{DataDir: other, Passphrase: "test-pass", DisableMDNS: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = o.Close()
	release, err := app.LockProfile(other)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	errb.Reset()
	if code := runInvites([]string{"status", "--guild", g.ID}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "another profile") {
		t.Fatalf("another profile: exit %d, %q", code, errb.String())
	}
}
