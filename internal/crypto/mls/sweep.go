package mls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The stored group state of a build from before 0.69.15 holds the epoch's
// encryption_secret, from which every message of the epoch can be opened
// again (review 37, S1). The engine converts such a state when it loads it and
// writes it without the secret when it next saves it, but a group nobody
// writes in is not saved, so its old state would stay on disk for as long as
// the group is idle. SweepStoredGroups rewrites each of them once at start.

// sweptMarker records that every group in the directory has been through the
// sweep, so later starts do not read every state again. Only a build older
// than 0.69.15 writes the old form, and the updater never installs one over
// a device that has run 0.69.15 (internal/bridge, mlsStateFloor).
const sweptMarker = "old-state-swept"

// SweepStoredGroups rewrites, in the current form, every group state under
// dir that is still in the old one, and reports how many it rewrote. e must
// be the engine NewPersistent opened on dir. A state that fails to rewrite is
// left as it is (it converts at its next save) and the sweep goes on; the
// marker is written only when every one succeeded.
func SweepStoredGroups(ctx context.Context, e Engine, dir string) (int, error) {
	me, ok := e.(*mlsEngine)
	if !ok || dir == "" {
		return 0, errors.New("mls: sweep needs the persistent engine")
	}
	marker := filepath.Join(dir, sweptMarker)
	if _, err := os.Stat(marker); err == nil {
		return 0, nil
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.bin"))
	if err != nil {
		return 0, err
	}
	var n int
	var errs []error
	for _, f := range files {
		if strings.Contains(filepath.Base(f), ".leaf.") {
			continue
		}
		gid, old, err := oldStateForm(f)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !old {
			continue
		}
		if err := me.c.RewriteGroupState(ctx, gid); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(f), err))
			continue
		}
		n++
	}
	if len(errs) > 0 {
		return n, errors.Join(errs...)
	}
	if len(files) == 0 {
		return 0, nil // nothing stored yet; a new device writes only the new form
	}
	return n, os.WriteFile(marker, []byte("1\n"), 0o600)
}

// oldStateForm reads a stored group state and reports its group id and
// whether it still holds encryption_secret, in the epoch secrets or as the
// root of a secret tree written before the deletion schedule (which has no
// epoch_id).
func oldStateForm(path string) (gid []byte, old bool, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	var st struct {
		GroupID      []byte `json:"group_id"`
		EpochSecrets *struct {
			EncryptionSecret []byte `json:"encryption_secret"`
		} `json:"epoch_secrets"`
		SecretTree *struct {
			EncryptionSecret []byte `json:"encryption_secret"`
			EpochID          []byte `json:"epoch_id"`
		} `json:"secret_tree"`
	}
	if json.Unmarshal(raw, &st) != nil || len(st.GroupID) == 0 {
		return nil, false, nil // not a group state: nothing of the sweep's
	}
	old = (st.EpochSecrets != nil && len(st.EpochSecrets.EncryptionSecret) > 0) ||
		(st.SecretTree != nil && (len(st.SecretTree.EncryptionSecret) > 0 || len(st.SecretTree.EpochID) == 0))
	return st.GroupID, old, nil
}
