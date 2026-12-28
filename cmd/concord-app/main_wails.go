//go:build wails

// Wails desktop front end. Built only with the `wails` tag (via `wails build`
// or `go build -tags wails .`) since it links the system WebView via cgo. The
// default build produces the browser-served variant in main_web.go, which needs
// no native dependencies.
//
// The frontend talks to the backend over the SAME HTTP surface as the web build
// (POST /rpc, SSE /events), mounted on the Wails asset server via Middleware.
// We deliberately do NOT rely on Wails' injected JS bindings (window.go.*): its
// binding generator deadlocks on newer Go toolchains, and -skipbindings (needed
// to build at all) means those bindings never appear — so the HTTP transport is
// what makes the desktop app actually work.
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"net/http"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/ZahakJ/concord/frontend"
	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/bridge"
	"github.com/ZahakJ/concord/internal/cli"
	"github.com/ZahakJ/concord/internal/httpapi"
	"github.com/ZahakJ/concord/internal/store"
)

// assets is the built UI (frontend/dist), embedded by package frontend.
var assets = frontend.Dist

// appIcon is embedded so the window/taskbar shows the Concorde logo even when
// building with a direct `go build -tags wails` (which bypasses the Wails CLI's
// icon injection). Windows takes its exe icon from build/versioninfo.json.
//
//go:embed build/appicon.png
var appIcon []byte

// flavour names this build in --version.
const flavour = "desktop"

const usage = `Usage: concord [flag]

Starts the Concord desktop app.

Flags:
  --version    print the version and exit
  --help       print this help and exit
` + uninstallHelp + `
Environment:
` + appEnvHelp

func main() {
	runBridgeChild()
	// Before anything else: --version must not relocate the binary (below),
	// open the profile or show a window.
	fs := flag.NewFlagSet("concord", flag.ContinueOnError)
	uninstall := new(bool)
	if uninstallHelp != "" {
		uninstall = fs.Bool("uninstall", false, "remove the installed copy and exit")
	}
	// The OS starts this app with a concord:// link as its only argument when
	// one is opened (the installers register the scheme); a link with
	// anything beside it is refused before any install step runs.
	joinLink, done, code := cli.StartArgs(fs, os.Args[1:], flavour, usage, os.Stdout, os.Stderr)
	if done {
		os.Exit(code)
	}

	tuneRenderer()
	// Windows and Linux: behave like a real installed app no matter where the
	// binary was launched from — self-install, register shortcuts or a menu
	// entry, and hand over to the installed copy.
	if ensureInstalled(*uninstall) {
		return
	}
	// Native build: the update check must only ever offer desktop assets.
	bridge.NativeBuild = true
	// Linux: find out before the page loads whether the webview can be handed a
	// media element without crashing (webkitmedia_linux.go).
	armMediaCheck()
	// Clear the parked binary from a completed self-update, if any.
	bridge.CleanupOldBinary()
	b := bridge.New(context.Background())
	// A restart (an update's Restart now) hands its unlock across the exec
	// (internal/bridge/unlockcarry.go).
	b.ClaimCarriedUnlock()
	if joinLink != "" && b.HoldJoinCode(joinLink) {
		fmt.Fprintln(os.Stderr, "concord: holding a join link from this launch")
	}
	dataDir, _ := appsvc.DataDir()
	var appCtx context.Context
	// trusted=true: the webview is native and unreachable from other origins, so
	// the /rpc CSRF guard isn't needed (and would reject the wails:// origin).
	api := httpapi.NewWith(b, true)

	err := wails.Run(&options.App{
		Title:     "Concord",
		Width:     1120,
		Height:    720,
		MinWidth:  860,
		MinHeight: 560,
		AssetServer: &assetserver.Options{
			Assets: assets,
			// Serve /rpc and /events ourselves; everything else falls through to
			// the embedded frontend assets.
			Middleware: func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/rpc":
						api.HandleRPC(w, r)
					case "/events":
						api.HandleEvents(w, r)
					case "/files/ingest":
						api.HandleFileIngest(w, r)
					case "/files/read":
						api.HandleFileRead(w, r)
					default:
						next.ServeHTTP(w, r)
					}
				})
			},
		},
		// One copy per profile. A second launch, the OS opening a concord://
		// link most often, hands its arguments here and exits; the link is
		// held for the page and the window is brought forward.
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: desktopInstanceID(dataDir),
			OnSecondInstanceLaunch: func(d options.SecondInstanceData) {
				if link := secondLaunchLink(d.Args); link != "" && b.HoldJoinCode(link) {
					fmt.Fprintln(os.Stderr, "concord: holding a join link from a second launch")
				}
				if appCtx != nil {
					wruntime.WindowUnminimise(appCtx)
					wruntime.WindowShow(appCtx)
				}
			},
		},
		BackgroundColour: &options.RGBA{R: 30, G: 32, B: 36, A: 1},
		Linux:            &linux.Options{Icon: appIcon},
		// macOS hands an opened concord:// link to the running app rather
		// than as an argument (the scheme is declared in wails.json, for a
		// .app built on a Mac). The same hold as a second launch.
		Mac: &mac.Options{OnUrlOpen: func(link string) {
			if b.HoldJoinCode(link) {
				fmt.Fprintln(os.Stderr, "concord: holding a join link the system opened")
			}
		}},
		OnStartup: func(ctx context.Context) {
			appCtx = ctx
			b.SetContext(ctx)
			// Grant the webview a microphone. Linux only, and it has to happen
			// here rather than at options time because Wails exposes no hook
			// for it — see webkitmedia_linux.go.
			armWebviewMedia()
			// The one dialog the desktop shell owns that the web build cannot:
			// choosing the folder an exported community was unpacked into. A
			// path typed into a text field is the fallback everywhere else, and
			// it is a bad first offer for a directory nobody has memorised.
			b.PickDirectory = func(title string) (string, error) {
				return wruntime.OpenDirectoryDialog(ctx, wruntime.OpenDialogOptions{Title: title})
			}
			// The import wizard's chooser: a folder (a whole export) or one
			// exported file.
			b.PickPath = func(title string, folder bool, start string) (string, error) {
				if folder {
					return wruntime.OpenDirectoryDialog(ctx, wruntime.OpenDialogOptions{Title: title, DefaultDirectory: start})
				}
				return wruntime.OpenFileDialog(ctx, wruntime.OpenDialogOptions{
					Title: title, DefaultDirectory: start,
					Filters: []wruntime.FileFilter{
						{DisplayName: "Chat exports (*.json)", Pattern: "*.json"},
						{DisplayName: "All files", Pattern: "*"},
					},
				})
			}
			// Large files are saved by the core, streamed from its store to
			// the path chosen here (bridge.SaveLargeFile), rather than through
			// the webview, which would have to hold the file.
			b.PickSaveFile = func(title, name string) (string, error) {
				return wruntime.SaveFileDialog(ctx, wruntime.SaveDialogOptions{Title: title, DefaultFilename: name})
			}
			// Events flow over the native Wails runtime (window.runtime.EventsOn),
			// which is injected even with -skipbindings — unlike the Go method
			// bindings (window.go.*), which aren't, hence RPC over HTTP.
			b.OnMessage = func(m bridge.MessageView) { wruntime.EventsEmit(ctx, "message", m) }
			b.OnPresence = func() { wruntime.EventsEmit(ctx, "presence", nil) }
			b.OnVoicePresence = func(v bridge.VoicePresence) { wruntime.EventsEmit(ctx, "voice-presence", v) }
			b.OnVoiceSignal = func(v bridge.VoiceSignal) { wruntime.EventsEmit(ctx, "voice-signal", v) }
			b.OnTyping = func(t bridge.TypingInfo) { wruntime.EventsEmit(ctx, "typing", t) }
			b.OnPanel = func(p bridge.PanelChange) { wruntime.EventsEmit(ctx, "panel", p) }
			b.OnGuildUpdate = func() { wruntime.EventsEmit(ctx, "guild-updated", nil) }
			b.OnGuildInvite = func(inv appsvc.GuildInvite) { wruntime.EventsEmit(ctx, "guild-invite", inv) }
			b.OnReadState = func(r bridge.ReadStateView) { wruntime.EventsEmit(ctx, "read-state", r) }
			b.OnReceipts = func(r bridge.ReceiptsView) { wruntime.EventsEmit(ctx, "receipts", r) }
			b.OnHidden = func(h bridge.HiddenView) { wruntime.EventsEmit(ctx, "message-hidden", h) }
			b.OnChatPrefs = func(m map[string]store.ChatPref) { wruntime.EventsEmit(ctx, "chat-prefs", m) }
			b.OnStory = func(u bridge.StoryUpdate) { wruntime.EventsEmit(ctx, "story", u) }
			b.OnChronicleImport = func(p appsvc.ChatImportProgress) { wruntime.EventsEmit(ctx, "chronicle-import", p) }
			// A join link is waiting; the page takes it (TakeJoinCode).
			b.OnJoinLink = func() { wruntime.EventsEmit(ctx, "join-link", nil) }
		},
		OnShutdown: func(context.Context) { b.Close() },
	})
	if err != nil {
		println("concord: " + err.Error())
	}
}
