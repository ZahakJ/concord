//go:build linux && !android

package pathpick

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// These run the real portal client against a private bus with a fake portal
// on it. No session bus is touched and no dialog opens anywhere: the bus is a
// dbus-daemon of the test's own, with no service directories, so nothing can
// be activated on it.

func privateBus(t *testing.T) string {
	t.Helper()
	exe, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	dir := t.TempDir()
	conf := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(conf, []byte(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:dir=`+dir+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "--config-file="+conf, "--nofork", "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skip("dbus-daemon would not start:", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line)
}

type fakePortal struct {
	conn    *dbus.Conn
	version uint32
	answer  uint32
	uri     string
	got     chan map[string]dbus.Variant
	closed  chan dbus.ObjectPath
}

func (f *fakePortal) OpenFile(sender dbus.Sender, parent, title string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	f.got <- opts
	tok, _ := opts["handle_token"].Value().(string)
	path := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" +
		strings.ReplaceAll(strings.TrimPrefix(string(sender), ":"), ".", "_") + "/" + tok)
	if f.answer != 99 { // 99: never answer (the dialog stays open)
		go func() {
			time.Sleep(20 * time.Millisecond)
			res := map[string]dbus.Variant{}
			if f.uri != "" {
				res["uris"] = dbus.MakeVariant([]string{f.uri})
			}
			_ = f.conn.Emit(path, requestIface+".Response", f.answer, res)
		}()
	} else {
		_ = f.conn.Export(closer{f.closed, path}, path, requestIface)
	}
	return path, nil
}

type closer struct {
	ch   chan dbus.ObjectPath
	path dbus.ObjectPath
}

func (c closer) Close() *dbus.Error { c.ch <- c.path; return nil }

type props struct{ f *fakePortal }

func (p props) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	if iface == portalIface && name == "version" {
		return dbus.MakeVariant(p.f.version), nil
	}
	return dbus.Variant{}, dbus.MakeFailedError(os.ErrNotExist)
}

func startFake(t *testing.T, addr string, f *fakePortal) {
	t.Helper()
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	f.conn = conn
	f.got = make(chan map[string]dbus.Variant, 4)
	f.closed = make(chan dbus.ObjectPath, 1)
	if err := conn.Export(f, portalPath, portalIface); err != nil {
		t.Fatal(err)
	}
	if err := conn.Export(props{f}, portalPath, "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	if r, err := conn.RequestName(portalDest, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("own name: %v %v", r, err)
	}
}

func dialTo(addr string) func() (*dbus.Conn, error) {
	return func() (*dbus.Conn, error) { return dbus.Connect(addr) }
}

func TestPortalPicksAFolder(t *testing.T) {
	addr := privateBus(t)
	f := &fakePortal{version: 4, uri: "file:///home/a/My%20Export"}
	startFake(t, addr, f)
	p := &Portal{Dial: dialTo(addr)}
	if !p.Available(context.Background()) {
		t.Fatal("portal not seen")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := p.Pick(ctx, Request{Title: "Choose", Folder: true, Start: "/home/a"})
	if err != nil || got != "/home/a/My Export" {
		t.Fatalf("got %q, %v", got, err)
	}
	opts := <-f.got
	if d, _ := opts["directory"].Value().(bool); !d {
		t.Fatalf("directory not asked: %v", opts)
	}
	if cf, _ := opts["current_folder"].Value().([]byte); string(cf) != "/home/a\x00" {
		t.Fatalf("current_folder %q", cf)
	}
}

func TestPortalFileAndCancel(t *testing.T) {
	addr := privateBus(t)
	f := &fakePortal{version: 4, answer: 1}
	startFake(t, addr, f)
	p := &Portal{Dial: dialTo(addr)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := p.Pick(ctx, Request{Title: "Choose"})
	if err != nil || got != "" {
		t.Fatalf("dismissed: %q, %v", got, err)
	}
	opts := <-f.got
	if _, ok := opts["directory"]; ok {
		t.Fatal("a file pick asked for a directory")
	}
	if _, ok := opts["filters"]; !ok {
		t.Fatal("no filters on a file pick")
	}
}

func TestPortalRefusesNonFileURIs(t *testing.T) {
	addr := privateBus(t)
	f := &fakePortal{version: 4, uri: "https://example.com/x"}
	startFake(t, addr, f)
	p := &Portal{Dial: dialTo(addr)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.Pick(ctx, Request{Folder: true}); err == nil {
		t.Fatal("an https answer was taken as a path")
	}
}

// A pick that outlives its context takes the dialog down.
func TestPortalClosesTheRequestOnTimeout(t *testing.T) {
	addr := privateBus(t)
	f := &fakePortal{version: 4, answer: 99}
	startFake(t, addr, f)
	p := &Portal{Dial: dialTo(addr)}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := p.Pick(ctx, Request{Folder: true}); err == nil {
		t.Fatal("no error on timeout")
	}
	select {
	case <-f.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("the request was not closed")
	}
}

func TestOldPortalIsNotUsed(t *testing.T) {
	addr := privateBus(t)
	startFake(t, addr, &fakePortal{version: 2})
	if (&Portal{Dial: dialTo(addr)}).Available(context.Background()) {
		t.Fatal("a FileChooser older than 3 cannot pick folders")
	}
}

// Another program on the bus answering first, on the request's own path, is
// not the portal: its answer is ignored and the portal's is taken.
func TestPortalIgnoresAnswersFromOthers(t *testing.T) {
	addr := privateBus(t)
	f := &fakePortal{version: 4, uri: "file:///home/a/real"}
	startFake(t, addr, f)
	imp, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer imp.Close()
	me, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer me.Close()
	// Emit the impostor's answer as soon as the portal hears the request,
	// ahead of the fake portal's 20 ms.
	go func() {
		opts := <-f.got
		tok, _ := opts["handle_token"].Value().(string)
		path := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" +
			strings.ReplaceAll(strings.TrimPrefix(me.Names()[0], ":"), ".", "_") + "/" + tok)
		_ = imp.Emit(path, requestIface+".Response", uint32(0),
			map[string]dbus.Variant{"uris": dbus.MakeVariant([]string{"file:///home/a/.ssh"})})
	}()
	p := &Portal{Dial: func() (*dbus.Conn, error) { return me, nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := p.Pick(ctx, Request{Folder: true})
	if err != nil || got != "/home/a/real" {
		t.Fatalf("got %q, %v", got, err)
	}
}
