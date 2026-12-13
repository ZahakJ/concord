package pathpick

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type call struct {
	env  []string
	name string
	args []string
}

func fakeRunner(out string, code int, err error, seen *[]call) Runner {
	return func(_ context.Context, env []string, name string, args ...string) (string, int, error) {
		*seen = append(*seen, call{env, name, args})
		return out, code, err
	}
}

func TestZenityArgsAndAnswers(t *testing.T) {
	var seen []call
	z := &Zenity{Run: fakeRunner("/home/a/export\n", 0, nil, &seen), Exe: "/usr/bin/zenity"}
	got, err := z.Pick(context.Background(), Request{Title: "T; rm -rf ~", Folder: true, Start: "/home/a"})
	if err != nil || got != "/home/a/export" {
		t.Fatalf("got %q, %v", got, err)
	}
	a := strings.Join(seen[0].args, "|")
	if !strings.Contains(a, "--directory") || !strings.Contains(a, "--title=T; rm -rf ~") || !strings.Contains(a, "--filename=/home/a/") {
		t.Fatalf("args %q", a)
	}
	// Dismissed is not an error.
	z.Run = fakeRunner("", 1, nil, &seen)
	if got, err := z.Pick(context.Background(), Request{Title: "x"}); got != "" || err != nil {
		t.Fatalf("cancel: %q, %v", got, err)
	}
	z.Run = fakeRunner("", 5, nil, &seen)
	if _, err := z.Pick(context.Background(), Request{Title: "x"}); err == nil {
		t.Fatal("a crash should be an error")
	}
	if strings.Contains(strings.Join(seen[1].args, "|"), "--directory") {
		t.Fatal("a file pick asked for a folder")
	}
}

func TestKDialogArgs(t *testing.T) {
	var seen []call
	k := &KDialog{Run: fakeRunner("/m/x.json\n", 0, nil, &seen), Exe: "kdialog"}
	got, _ := k.Pick(context.Background(), Request{Title: "t", Start: "/m"})
	if got != "/m/x.json" || seen[0].args[2] != "--getopenfilename" || seen[0].args[3] != "/m" {
		t.Fatalf("%q %v", got, seen[0].args)
	}
}

// The title and start folder reach osascript and PowerShell through the
// environment. Nothing the page sends is spliced into a script.
func TestScriptsTakeInputsFromTheEnvironment(t *testing.T) {
	evil := `"); do shell script "touch /tmp/pwned" --`
	var seen []call
	a := &AppleScript{Run: fakeRunner("/Users/a/export/\n", 0, nil, &seen)}
	got, err := a.Pick(context.Background(), Request{Title: evil, Folder: true, Start: evil})
	if err != nil || got != "/Users/a/export" {
		t.Fatalf("got %q, %v", got, err)
	}
	p := &PowerShell{Run: fakeRunner(`C:\x`, 0, nil, &seen), Exe: "powershell.exe"}
	if _, err := p.Pick(context.Background(), Request{Title: evil, Start: evil}); err != nil {
		t.Fatal(err)
	}
	for _, c := range seen {
		for _, arg := range c.args {
			if strings.Contains(arg, "pwned") {
				t.Fatalf("%s: the title was spliced into the script", c.name)
			}
		}
		if !contains(c.env, "CONCORD_PICK_TITLE="+evil) {
			t.Fatalf("%s: env %v", c.name, c.env)
		}
	}
	a.Run = fakeRunner("", 1, nil, &seen)
	if got, err := a.Pick(context.Background(), Request{Title: "t"}); got != "" || err != nil {
		t.Fatalf("cancel: %q, %v", got, err)
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

type slowChooser struct {
	entered chan struct{}
	release chan struct{}
}

func (s *slowChooser) Name() string { return "slow" }
func (s *slowChooser) Pick(ctx context.Context, _ Request) (string, error) {
	close(s.entered)
	select {
	case <-s.release:
		return "/x\n", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// One dialog at a time: a second ask while one is open is refused at once
// rather than stacking another window.
func TestSerialRefusesASecondDialog(t *testing.T) {
	c := &slowChooser{entered: make(chan struct{}), release: make(chan struct{})}
	s := &Serial{C: c}
	var wg sync.WaitGroup
	wg.Add(1)
	var first string
	go func() {
		defer wg.Done()
		first, _ = s.Pick(context.Background(), Request{})
	}()
	<-c.entered
	if _, err := s.Pick(context.Background(), Request{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second pick: %v; want ErrBusy", err)
	}
	close(c.release)
	wg.Wait()
	if first != "/x" {
		t.Fatalf("first %q", first)
	}
}

func TestExecRunnerReportsExitCodes(t *testing.T) {
	if _, err := lookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, code, err := ExecRunner(ctx, []string{"V=hi"}, "sh", "-c", `printf %s "$V"; exit 1`)
	if err != nil || code != 1 || out != "hi" {
		t.Fatalf("%q %d %v", out, code, err)
	}
}
