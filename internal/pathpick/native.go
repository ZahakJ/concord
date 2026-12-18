package pathpick

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Request is one ask of a native chooser.
type Request struct {
	Title  string
	Folder bool   // a folder; otherwise a file
	Start  string // the folder to open in, if any (already resolved)
}

// Chooser opens the platform's file chooser. Pick returns the chosen path, or
// "" when the person dismissed it — which is not an error.
type Chooser interface {
	Name() string
	Pick(ctx context.Context, req Request) (string, error)
}

// ErrBusy is returned while another chooser is open: one dialog at a time,
// whatever the page asks.
var ErrBusy = errors.New("a file chooser is already open")

// Runner runs a helper program and returns what it printed. A non-zero exit
// is reported through code, not err; err is for a program that could not run.
type Runner func(ctx context.Context, env []string, name string, args ...string) (stdout string, code int, err error)

// ExecRunner runs the program for real.
func ExecRunner(ctx context.Context, env []string, name string, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.String(), ee.ExitCode(), nil
	}
	if err != nil {
		return "", -1, err
	}
	return out.String(), 0, nil
}

// pickTimeout bounds how long a dialog may stay open: long enough to go
// looking for a folder, short enough that a forgotten dialog lets go.
const pickTimeout = 15 * time.Minute

// Serial wraps a chooser so only one dialog is open at a time.
type Serial struct {
	C  Chooser
	mu sync.Mutex
}

func (s *Serial) Name() string { return s.C.Name() }

func (s *Serial) Pick(ctx context.Context, req Request) (string, error) {
	if !s.mu.TryLock() {
		return "", ErrBusy
	}
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, pickTimeout)
	defer cancel()
	p, err := s.C.Pick(ctx, req)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(p, "\r\n"), nil
}

// lookPath is exec.LookPath, replaceable in tests.
var lookPath = exec.LookPath

// hasDisplay reports whether a graphical session is reachable from this
// process — a core started from a plain SSH login has none, and a dialog
// there would open nowhere.
func hasDisplay() bool {
	return os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != ""
}

// Native finds this machine's chooser, or nil. Linux tries the desktop portal
// first, then zenity, then kdialog; macOS uses osascript and Windows
// PowerShell. Finding it opens nothing.
func Native() Chooser {
	var c Chooser
	switch runtime.GOOS {
	case "darwin":
		if _, err := lookPath("osascript"); err == nil {
			c = &AppleScript{Run: ExecRunner}
		}
	case "windows":
		if p, err := lookPath("powershell.exe"); err == nil {
			c = &PowerShell{Run: ExecRunner, Exe: p}
		}
	case "android":
		return nil
	default:
		if p := portalChooser(); p != nil {
			c = p
		} else if !hasDisplay() {
			return nil
		} else if p, err := lookPath("zenity"); err == nil {
			c = &Zenity{Run: ExecRunner, Exe: p}
		} else if p, err := lookPath("kdialog"); err == nil {
			c = &KDialog{Run: ExecRunner, Exe: p}
		}
	}
	if c == nil {
		return nil
	}
	return &Serial{C: c}
}

// ---- zenity / kdialog ----

// Zenity is GNOME's dialog helper.
type Zenity struct {
	Run Runner
	Exe string
}

func (z *Zenity) Name() string { return "zenity" }

func (z *Zenity) Pick(ctx context.Context, req Request) (string, error) {
	args := []string{"--file-selection", "--title=" + req.Title}
	if req.Folder {
		args = append(args, "--directory")
	} else {
		args = append(args, "--file-filter=Chat exports | *.json", "--file-filter=All files | *")
	}
	if req.Start != "" {
		args = append(args, "--filename="+strings.TrimRight(req.Start, "/")+"/")
	}
	out, code, err := z.Run(ctx, nil, z.Exe, args...)
	return dialogResult(out, code, err)
}

// KDialog is KDE's.
type KDialog struct {
	Run Runner
	Exe string
}

func (k *KDialog) Name() string { return "kdialog" }

func (k *KDialog) Pick(ctx context.Context, req Request) (string, error) {
	start := req.Start
	if start == "" {
		start, _ = os.UserHomeDir()
	}
	var args []string
	if req.Folder {
		args = []string{"--title", req.Title, "--getexistingdirectory", start}
	} else {
		args = []string{"--title", req.Title, "--getopenfilename", start, "*.json|Chat exports\n*|All files"}
	}
	out, code, err := k.Run(ctx, nil, k.Exe, args...)
	return dialogResult(out, code, err)
}

// dialogResult reads a helper's answer: exit 0 with a path is a choice, exit
// 1 is a dismissal, anything else is a failure.
func dialogResult(out string, code int, err error) (string, error) {
	if err != nil {
		return "", err
	}
	switch code {
	case 0:
		return strings.TrimRight(out, "\r\n"), nil
	case 1:
		return "", nil
	}
	return "", errors.New("the file chooser failed")
}

// ---- macOS ----

// AppleScript asks Finder's chooser through osascript. The prompt and start
// folder go in through the environment (system attribute), never spliced into
// the script, so no title can change what the script does.
type AppleScript struct{ Run Runner }

func (a *AppleScript) Name() string { return "osascript" }

func (a *AppleScript) Pick(ctx context.Context, req Request) (string, error) {
	what := "choose file of type {\"json\", \"public.json\"}"
	if req.Folder {
		what = "choose folder"
	}
	script := `set p to system attribute "CONCORD_PICK_TITLE"
set s to system attribute "CONCORD_PICK_START"
if s is "" then
	POSIX path of (` + what + ` with prompt p)
else
	POSIX path of (` + what + ` with prompt p default location (POSIX file s))
end if`
	env := []string{"CONCORD_PICK_TITLE=" + req.Title, "CONCORD_PICK_START=" + req.Start}
	out, code, err := a.Run(ctx, env, "osascript", "-e", script)
	if err != nil {
		return "", err
	}
	if code != 0 {
		// -128 is "User canceled"; every non-zero exit reads as a dismissal,
		// since osascript says nothing more useful for the others.
		return "", nil
	}
	p := strings.TrimRight(out, "\r\n")
	if req.Folder && len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	return p, nil
}

// ---- Windows ----

// PowerShell opens the Windows Forms dialogs. As on macOS the inputs travel
// in the environment, not in the script text.
type PowerShell struct {
	Run Runner
	Exe string
}

func (p *PowerShell) Name() string { return "powershell" }

func (p *PowerShell) Pick(ctx context.Context, req Request) (string, error) {
	var script string
	if req.Folder {
		script = `Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = $env:CONCORD_PICK_TITLE
$d.UseDescriptionForTitle = $true
if ($env:CONCORD_PICK_START) { $d.SelectedPath = $env:CONCORD_PICK_START }
if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.SelectedPath) } else { exit 1 }`
	} else {
		script = `Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.OpenFileDialog
$d.Title = $env:CONCORD_PICK_TITLE
$d.Filter = 'Chat exports (*.json)|*.json|All files (*.*)|*.*'
if ($env:CONCORD_PICK_START) { $d.InitialDirectory = $env:CONCORD_PICK_START }
if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.FileName) } else { exit 1 }`
	}
	env := []string{"CONCORD_PICK_TITLE=" + req.Title, "CONCORD_PICK_START=" + req.Start}
	out, code, err := p.Run(ctx, env, p.Exe, "-NoProfile", "-NonInteractive", "-STA", "-Command", script)
	return dialogResult(out, code, err)
}
