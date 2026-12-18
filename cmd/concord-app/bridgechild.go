package main

import (
	"os"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/mirror/bridgecmd"
	"github.com/ZahakJ/concord/internal/mirror/hostproto"
)

// runBridgeChild runs this binary as the bridge child the app starts for a
// guild's Discord mirror (docs/DISCORD-BRIDGE.md 1.1), and exits. It is
// checked before anything else in main: the child opens no window, installs
// nothing and never touches the owner's profile; CONCORD_HOME names the
// bridge's own directory.
func runBridgeChild() {
	if len(os.Args) != 2 || os.Args[1] != hostproto.ChildFlag {
		return
	}
	os.Exit(bridgecmd.RunChild(bridgecmd.Env{Config: func(dataDir, pass string) appsvc.Config {
		return appsvc.Config{DataDir: dataDir, Passphrase: pass, DisableMDNS: os.Getenv("CONCORD_DISABLE_MDNS") == "1"}
	}}))
}
