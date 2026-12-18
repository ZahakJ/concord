package bridge

import (
	"context"
	"strings"

	"github.com/ZahakJ/concord/internal/pathpick"
)

// ---- choosing a path for an import ----
//
// Three calls, all reached only through Dispatch, so all behind the bearer
// token and refused while the App Lock gate is shut. ImportPicker says what
// this shell can do. ChooseImportPath opens the native chooser, and the page
// calls it only from a click. BrowseDir is the fallback: a listing the core
// serves, held to the rules in internal/pathpick (names and sizes only, under
// the home and the mounted data disks, symlinks resolved before the check).

// PickerInfo is what the import wizard needs to draw its picker.
type PickerInfo struct {
	// Native is true when a chooser of this machine's can be opened.
	Native bool `json:"native"`
	// Via names it: "desktop", "portal", "zenity", "kdialog", "osascript",
	// "powershell".
	Via    string           `json:"via,omitempty"`
	Home   string           `json:"home,omitempty"`
	Places []pathpick.Place `json:"places"`
}

func (b *Bridge) rules() *pathpick.Rules {
	b.pickMu.Lock()
	defer b.pickMu.Unlock()
	if b.pathRules == nil {
		b.pathRules = pathpick.Default()
	}
	return b.pathRules
}

// SetPathRules replaces the browse roots (tests).
func (b *Bridge) SetPathRules(r *pathpick.Rules) {
	b.pickMu.Lock()
	b.pathRules = r
	b.pickMu.Unlock()
}

func (b *Bridge) nativeChooser() pathpick.Chooser {
	b.pickMu.Lock()
	defer b.pickMu.Unlock()
	if b.chooser == nil && b.FindChooser != nil {
		b.chooser = b.FindChooser()
	}
	return b.chooser
}

// ImportPicker reports the chooser and the quick places.
func (b *Bridge) ImportPicker() PickerInfo {
	r := b.rules()
	info := PickerInfo{Home: r.Home(), Places: r.Places()}
	if info.Places == nil {
		info.Places = []pathpick.Place{}
	}
	if b.PickPath != nil {
		info.Native, info.Via = true, "desktop"
	} else if c := b.nativeChooser(); c != nil {
		info.Native, info.Via = true, c.Name()
	}
	return info
}

// ChooseImportPath opens the native chooser for a folder or a file and
// returns what was chosen, or "" when it was dismissed. A start folder the
// rules refuse is dropped, not an error: it only says where to open.
func (b *Bridge) ChooseImportPath(folder bool, start string) (string, error) {
	if start != "" {
		if real, err := b.rules().Resolve(start); err == nil {
			start = real
		} else {
			start = ""
		}
	}
	title := "Choose the exported chat folder"
	if !folder {
		title = "Choose an exported chat file"
	}
	if b.PickPath != nil {
		return b.PickPath(title, folder, start)
	}
	c := b.nativeChooser()
	if c == nil {
		return "", nil
	}
	ctx := b.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	p, err := c.Pick(ctx, pathpick.Request{Title: title, Folder: folder, Start: start})
	return strings.TrimSpace(p), err
}

// BrowseDir lists one folder for the in-app browser.
func (b *Bridge) BrowseDir(path string, hidden bool) (*pathpick.Listing, error) {
	return b.rules().List(path, hidden)
}
