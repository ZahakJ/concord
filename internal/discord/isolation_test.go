package discord

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/ZahakJ/concord"

// allowedImporters are the only packages that may import this one: itself
// and its fake. The bridge's Discord adapter (bridgeImporters) is the one
// other, and nothing else ever is: decision 1 compiles the Discord code in,
// but only into the bridge process's path (10).
var allowedImporters = []string{"internal/discord"}

// bridgeImporters may import this package, and are themselves importable
// only from the bridge command (adapterImporters): the adapter is Concord's
// side of the line, so the rule that this package import nothing of
// Concord's does not bind it.
var (
	bridgeImporters  = []string{"internal/mirror/discordnet"}
	adapterImporters = []string{"cmd/concord", "internal/mirror/discordnet", "internal/mirror/bridgecmd"}
	// The bridge process itself is started only by the two binaries' main
	// packages, before they open any account (S8: the desktop app starts
	// its own binary as the bridge child).
	processImporters = []string{"cmd/concord", "cmd/concord-app"}
)

func within(rel string, list []string) bool {
	for _, a := range list {
		if rel == a || strings.HasPrefix(rel, a+"/") {
			return true
		}
	}
	return false
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, _ := os.Getwd()
	for {
		if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && strings.Contains(string(b), "module "+modulePath+"\n") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func TestOnlyTheBridgeImportsDiscord(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", ".dev", "dist", "frontend", "apps":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return nil
		}
		checked++
		rel, _ := filepath.Rel(root, filepath.Dir(p))
		rel = filepath.ToSlash(rel)
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			inside := within(rel, allowedImporters)
			if strings.HasPrefix(path, modulePath+"/internal/discord") && !inside && !within(rel, bridgeImporters) {
				t.Errorf("%s imports %s; only the bridge process may", rel, path)
			}
			if strings.HasPrefix(path, modulePath+"/internal/mirror/discordnet") && !within(rel, adapterImporters) {
				t.Errorf("%s imports %s; only the bridge command may", rel, path)
			}
			if strings.HasPrefix(path, modulePath+"/internal/mirror/bridgecmd") && !within(rel, processImporters) && !within(rel, []string{"internal/mirror/bridgecmd"}) {
				t.Errorf("%s imports %s; only the binaries' main packages may", rel, path)
			}
			// And this package leans on nothing of Concord's: it holds no key
			// and sees no Concord message.
			if inside && strings.HasPrefix(path, modulePath+"/") && !strings.HasPrefix(path, modulePath+"/internal/discord") {
				t.Errorf("%s imports %s; the Discord client imports nothing of Concord's", rel, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 100 {
		t.Fatalf("checked only %d files", checked)
	}
}
