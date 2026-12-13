//go:build linux && !android

package pathpick

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	portalDest   = "org.freedesktop.portal.Desktop"
	portalPath   = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	portalIface  = "org.freedesktop.portal.FileChooser"
	requestIface = "org.freedesktop.portal.Request"
)

// Portal is xdg-desktop-portal's FileChooser: the desktop's own dialog
// (GTK's, KDE's, whichever the session configured), drawn by the portal
// process, with the chosen path handed back over D-Bus. Nothing is linked in
// for it but the D-Bus client the core already uses for media keys.
type Portal struct {
	// Dial opens a private connection to the session bus. Each pick has its
	// own: the portal answers on the Request object named after the caller's
	// unique name, and closes the request if that name goes away.
	Dial func() (*dbus.Conn, error)
}

func (p *Portal) Name() string { return "portal" }

// DialSession connects privately to the session bus.
func DialSession() (*dbus.Conn, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// portalChooser is the portal when the session bus has one with a
// FileChooser, else nil. Asking is a property read, not a dialog.
func portalChooser() Chooser {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		if rt := os.Getenv("XDG_RUNTIME_DIR"); rt == "" {
			return nil
		} else if _, err := os.Stat(filepath.Join(rt, "bus")); err != nil {
			return nil
		}
	}
	p := &Portal{Dial: DialSession}
	if !p.Available(context.Background()) {
		return nil
	}
	return p
}

// Available reports whether the bus has a portal with a FileChooser of a
// version that can choose folders (3, 2020).
func (p *Portal) Available(ctx context.Context) bool {
	conn, err := p.Dial()
	if err != nil {
		return false
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var v dbus.Variant
	err = conn.Object(portalDest, portalPath).CallWithContext(ctx,
		"org.freedesktop.DBus.Properties.Get", 0, portalIface, "version").Store(&v)
	if err != nil {
		return false
	}
	n, ok := v.Value().(uint32)
	return ok && n >= 3
}

func (p *Portal) Pick(ctx context.Context, req Request) (string, error) {
	conn, err := p.Dial()
	if err != nil {
		return "", err
	}
	defer conn.Close()
	names := conn.Names()
	if len(names) == 0 {
		return "", errors.New("portal: no bus name")
	}
	var tok [8]byte
	_, _ = rand.Read(tok[:])
	token := "concord_" + hex.EncodeToString(tok[:])
	sender := strings.ReplaceAll(strings.TrimPrefix(names[0], ":"), ".", "_")
	want := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + token)

	// Only the portal's own answer counts: any program on the session bus can
	// emit a Response on the request's path, so the sender is checked against
	// the unique name that owns the portal's well-known name.
	var owner string
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, portalDest).Store(&owner); err != nil {
		return "", err
	}

	// Subscribe before asking: the answer can arrive before the call returns.
	if err := conn.AddMatchSignal(
		dbus.WithMatchSender(owner),
		dbus.WithMatchInterface(requestIface),
		dbus.WithMatchMember("Response"),
		dbus.WithMatchPathNamespace("/org/freedesktop/portal/desktop/request/"+dbus.ObjectPath(sender)),
	); err != nil {
		return "", err
	}
	sigs := make(chan *dbus.Signal, 8)
	conn.Signal(sigs)

	opts := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(token),
		"modal":        dbus.MakeVariant(true),
	}
	if req.Folder {
		opts["directory"] = dbus.MakeVariant(true)
	} else {
		opts["filters"] = dbus.MakeVariant([]struct {
			Name  string
			Rules []struct {
				Kind    uint32
				Pattern string
			}
		}{
			{"Chat exports", []struct {
				Kind    uint32
				Pattern string
			}{{0, "*.json"}, {1, "application/json"}}},
			{"All files", []struct {
				Kind    uint32
				Pattern string
			}{{0, "*"}}},
		})
	}
	if req.Start != "" {
		// current_folder is a NUL-terminated byte string.
		opts["current_folder"] = dbus.MakeVariant(append([]byte(req.Start), 0))
	}
	var handle dbus.ObjectPath
	if err := conn.Object(portalDest, portalPath).CallWithContext(ctx,
		portalIface+".OpenFile", 0, "", req.Title, opts).Store(&handle); err != nil {
		return "", err
	}
	if handle == "" {
		handle = want
	}
	for {
		select {
		case <-ctx.Done():
			// Take the dialog down rather than leave it waiting for nobody.
			_ = conn.Object(portalDest, handle).Call(requestIface+".Close", dbus.FlagNoReplyExpected).Err
			return "", ctx.Err()
		case s, ok := <-sigs:
			if !ok {
				return "", errors.New("portal: the bus went away")
			}
			if s.Sender != owner || s.Path != handle || s.Name != requestIface+".Response" || len(s.Body) < 2 {
				continue
			}
			code, _ := s.Body[0].(uint32)
			if code != 0 {
				return "", nil // 1 dismissed, 2 ended some other way
			}
			res, _ := s.Body[1].(map[string]dbus.Variant)
			uris, _ := res["uris"].Value().([]string)
			if len(uris) == 0 {
				return "", nil
			}
			return pathOfURI(uris[0])
		}
	}
}

// pathOfURI turns the portal's file:// URI into a path.
func pathOfURI(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return "", errors.New("portal: the chooser answered with something that is not a file")
	}
	return filepath.Clean(u.Path), nil
}
