// Package app is layer 6 of Concord: it orchestrates the lower layers
// (identity, net, domain, media, store) and is the single surface the UI binds
// to. This file owns the on-disk layout so every entry point — the Wails GUI
// and the headless CLI alike — agrees on where Concord keeps its data.
package app

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

// appDir is the subdirectory under the OS config root where Concord stores all
// per-user state.
const appDir = "concord"

// ErrNoHomeUnderTest: code running under `go test` asked for the default data
// directory without CONCORD_HOME set. The default is a real profile.
var ErrNoHomeUnderTest = errors.New("app: no CONCORD_HOME set under go test; refusing to use the default data directory")

// startConfigDir is the user's config directory as the process started:
// under go test, the developer's own, where their real profile lives.
var startConfigDir, _ = os.UserConfigDir()

// insideRealProfile reports whether dir is, or lies inside, the default
// profile directory of the user the process started as. A test that set
// CONCORD_HOME there would read, write or erase a real profile.
func insideRealProfile(dir string) bool {
	if startConfigDir == "" {
		return false
	}
	real := filepath.Join(startConfigDir, appDir)
	abs, err := filepath.Abs(dir)
	if err != nil {
		return true
	}
	for _, p := range []string{abs, resolvedOr(abs)} {
		rel, err := filepath.Rel(resolvedOr(real), p)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
		rel, err = filepath.Rel(real, p)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// IsDefaultProfile reports whether dir is, or lies inside, the default
// profile directory of the user the process started as: the account a person
// uses in the app.
func IsDefaultProfile(dir string) bool { return insideRealProfile(dir) }

func resolvedOr(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// DataDir returns Concord's per-user data directory, creating it if needed.
// It follows OS conventions via os.UserConfigDir (e.g. ~/.config/concord on
// Linux). CONCORD_HOME overrides it, which is what lets us run several
// isolated instances on one machine for local multi-peer testing.
func DataDir() (string, error) {
	if override := os.Getenv("CONCORD_HOME"); override != "" {
		if testing.Testing() && insideRealProfile(override) {
			return "", ErrNoHomeUnderTest
		}
		if err := os.MkdirAll(override, 0o700); err != nil {
			return "", err
		}
		return override, nil
	}
	// A test binary never gets the real profile. Tests name their own
	// directory (CONCORD_HOME, or an explicit path); one that forgot, or one
	// that relied on a check to stop it before this line, is refused here
	// instead of reading, writing or erasing whatever the developer keeps in
	// the default directory.
	if testing.Testing() {
		return "", ErrNoHomeUnderTest
	}
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, appDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// KeystorePath returns the path to the encrypted identity keystore in the
// default data directory.
func KeystorePath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return keystorePathIn(dir), nil
}

// keystorePathIn returns the keystore path within an explicit data directory.
func keystorePathIn(dataDir string) string {
	return filepath.Join(dataDir, "keystore.json")
}

// dbPathIn returns the encrypted database path within an explicit data directory.
func dbPathIn(dataDir string) string {
	return filepath.Join(dataDir, "concord.db")
}

// WouldCreateAccount: an unlock of dataDir would make a new account: an
// erase is pending (the start finishes it, then creates one), or nothing of
// an account is there (no keystore, no data).
func WouldCreateAccount(dataDir string) bool {
	return erasePendingIn(dataDir) || (!identity.HasKeystore(keystorePathIn(dataDir)) && !hasAccountData(dataDir))
}

// HasIdentity reports whether an identity keystore already exists in dataDir,
// so the UI can show "unlock" vs "create a passphrase".
//
// A device whose erase has not finished (erasePendingIn) has none: nothing of
// the account it held is shown.
func HasIdentity(dataDir string) bool {
	return identity.HasKeystore(keystorePathIn(dataDir)) && !erasePendingIn(dataDir)
}

// ResetIdentityIf wipes the identity and all data tied to it (keystore,
// database, MLS group state), for an erase confirmed for what still
// recognises: the device as a screen showed it, or the account and device a
// revocation named. Taking the keystore lock, asking still, removing the
// keystore and then the data are one hold of the lock, so a restore or link
// that another window or process finished in between is not erased on a yes
// that was given for something else. first, when set, runs in that hold
// after still has said yes and before anything is removed (the Settings wipe
// closes its session there, so a refusal leaves the session running).
//
// Nothing is removed when still says no (identity.ErrKeystoreChanged) or the
// lock cannot be had (identity.ErrKeystoreBusy): without the lock, still
// cannot be asked about what the erase would remove. A failure to remove the
// keystore leaves the data; one removing the data is ErrDataNotErased.
//
// Once still has said yes, the erase record is written before anything is
// removed (see eraserecord.go) and removed after everything else: an erase
// stopped at any point is finished by the next start, restore or link
// (finishInterruptedErase) before it opens anything. A failure to write the
// record, or to remove the keystore, erases nothing and leaves no record.
func ResetIdentityIf(dataDir string, still func() bool, first func()) error {
	return resetIdentityIf(dataDir, false, still, first)
}

// resetIdentityIf is ResetIdentityIf, recording whether the erase is an
// unlink's.
func resetIdentityIf(dataDir string, unlinked bool, still func() bool, first func()) error {
	if still == nil {
		return errNoEraseCheck
	}
	var rerr, derr error
	recorded := false
	err := removeKeystore(keystorePathIn(dataDir), func() bool {
		if !still() {
			return false
		}
		if rerr = writeEraseRecord(dataDir, unlinked); rerr != nil {
			return false
		}
		recorded = true
		if first != nil {
			first()
		}
		return true
	}, func() {
		derr = eraseRecordedData(dataDir)
	})
	if rerr != nil {
		return rerr
	}
	if err != nil {
		if recorded {
			// The keystore could not be removed: nothing was erased, and the
			// erase is not left to be finished later.
			_ = removeEraseRecord(dataDir)
		}
		return err
	}
	return derr
}

// eraseRecordedData is the part of a recorded erase after the keystore: the
// account data, then the record. For a caller holding the keystore lock.
func eraseRecordedData(dataDir string) error {
	if err := eraseStep("keystore"); err != nil {
		return err
	}
	if err := resetDataIn(dataDir); err != nil {
		return err
	}
	if err := removeEraseRecord(dataDir); err != nil {
		return &DataLeftError{Files: []string{eraseRecordName}}
	}
	return nil
}

// finishInterruptedErase finishes an erase of dataDir that began and did not
// finish (its record is here), under the keystore lock: the keystore it named,
// then the account data, then the record. unlinked reports that it was an
// unlink's erase and it is now finished. A record naming a keystore that is
// not the one here is stale: it is removed, and nothing else is.
//
// While it returns an error the record stays, and so does the refusal to open
// or create anything here (ErrEraseUnfinished).
func finishInterruptedErase(dataDir string) (unlinked bool, err error) {
	if !erasePendingIn(dataDir) {
		return false, nil
	}
	rec, err := readEraseRecord(dataDir)
	if err != nil {
		return false, fmt.Errorf("%w: its record cannot be read: %w", ErrEraseUnfinished, err)
	}
	stale := false
	var cerr, derr error
	err = removeKeystore(keystorePathIn(dataDir), func() bool {
		ok, aerr := eraseRecordApplies(dataDir, rec)
		switch {
		case aerr != nil:
			cerr = aerr
			return false
		case !ok:
			stale = true
			cerr = removeEraseRecord(dataDir)
			return false
		}
		return true
	}, func() {
		derr = eraseRecordedData(dataDir)
	})
	switch {
	case stale && cerr == nil:
		log.Printf("concord/app: an unfinished erase named a keystore that is no longer here; the keystore here is kept")
		return false, nil
	case cerr != nil:
		return false, fmt.Errorf("%w: %w", ErrEraseUnfinished, cerr)
	case err != nil:
		return false, fmt.Errorf("%w: %w", ErrEraseUnfinished, err)
	case derr != nil:
		err = fmt.Errorf("%w: %w. %s", ErrEraseUnfinished, derr, eraseHeldAdvice)
		if rec.Unlinked {
			err = fmt.Errorf("%w: %w", ErrDeviceUnlinkedNotErased, err)
		}
		return false, err
	}
	log.Printf("concord/app: finished an erase of this device that had not finished")
	return rec.Unlinked, nil
}

// errNoEraseCheck: ResetIdentityIf was called without a check. Nothing was
// erased.
var errNoEraseCheck = errors.New("app: an erase was asked for with nothing to check it against; nothing was erased")

// removeLeftoverEraseRecord removes the erase record an interim build wrote
// when a wipe began. It authorises nothing either way (nothing reads it);
// once a keystore has opened or been created it is only litter.
func removeLeftoverEraseRecord(dataDir string) {
	_ = os.Remove(filepath.Join(dataDir, "data-erase-pending"))
}

// removeKeystore is identity.RemoveKeystoreIf, a variable so a test can make
// the keystore erase defer or fail.
var removeKeystore = identity.RemoveKeystoreIf

// ErrDataNotErased: some of an erased account's data (database, peer cache,
// device marker, group state) could not be removed; the error names what is
// left. Nothing new is created beside it (guardCreate), and nothing removes
// it later on its own: the user chooses again.
var ErrDataNotErased = errors.New("app: some of this device's data could not be removed")

// ErrDataWithoutKeystore refuses to set up a new account on a device that has
// another account's data but no keystore, and no record that its erase was
// asked for. Nothing is deleted on an inference: the keystore may be lost,
// on a drive not mounted, or not copied back yet. The way forward is the
// recovery phrase (which keeps the data if it is that account's) or an
// explicit start over.
var ErrDataWithoutKeystore = errors.New("app: this device has an account's data but no keystore to open it")

func init() { identity.CreateGuard = guardCreate }

// guardCreate is identity.CreateGuard: run under the keystore lock inside a
// first-run create. No account data here: go ahead. Any account data with no
// keystore: refuse, deleting nothing and creating nothing. Data is deleted
// only by an erase the user confirms in that moment (start over, the wipe,
// or a confirmed restore or link), never on anyone's inference.
func guardCreate(keystorePath string) error {
	if erasePendingIn(filepath.Dir(keystorePath)) {
		return ErrEraseUnfinished
	}
	if hasAccountData(filepath.Dir(keystorePath)) {
		return ErrDataWithoutKeystore
	}
	return nil
}

// accountDataFiles are the files that are an account's data, beside the
// group-state directory (mls/). hasAccountData, dataIdentity and resetDataIn
// all work from this one list, so what counts as data, what a confirmation
// is bound to, and what an erase removes cannot drift apart.
func accountDataFiles(dataDir string) []string {
	return []string{
		dbPathIn(dataDir), dbPathIn(dataDir) + "-wal", dbPathIn(dataDir) + "-shm",
		peerCachePath(dataDir), peerCachePath(dataDir) + ".tmp",
		deviceMarkerPath(dataDir), deviceMarkerPath(dataDir) + ".tmp",
	}
}

// dataIdentity names the account data on the device (accountDataFiles and
// the group-state directory's contents) by what they are on disk, without
// reading them: a confirmation shown for this data, or an erase decided on
// it, is not applied to data that has since been replaced, copied in or
// written. "" when there is none.
func dataIdentity(dataDir string) string {
	db := dbPathIn(dataDir)
	_, dbErr := os.Lstat(db)
	var parts []string
	for _, p := range accountDataFiles(dataDir) {
		// Beside the database, its -wal and -shm are left out: merely reading
		// the database (the account check, the name the dialog shows) creates
		// or touches them, so they would change the identity by being looked
		// at. Content written into the -wal by a process that has the database
		// open is therefore not seen (a stated limit). Without the database
		// nothing reads them, so a lone side file counts like any other.
		if dbErr == nil && (p == db+"-wal" || p == db+"-shm") {
			continue
		}
		if fi, err := os.Lstat(p); err == nil {
			parts = append(parts, filepath.Base(p)+"="+identity.FileIdentity(fi))
		}
	}
	_ = filepath.WalkDir(filepath.Join(dataDir, "mls"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, ierr := d.Info(); ierr == nil {
			rel, _ := filepath.Rel(dataDir, p)
			parts = append(parts, rel+"="+identity.FileIdentity(fi))
		}
		return nil
	})
	return strings.Join(parts, ";")
}

// errDataChanged: the account data on the device is not what a restore or
// link decided on (it changed, or appeared, in between). Nothing was erased.
var errDataChanged = fmt.Errorf("%w (the data on this device changed)", identity.ErrKeystoreChanged)

// eraseIfUnchanged is the eraseOld of a restore or link that decided, on
// seen, to erase the device's data: under the keystore lock, at the write,
// it erases only if the data is still exactly seen. Data that appeared or
// changed meanwhile was never confirmed for erasing, and is left.
func eraseIfUnchanged(dataDir, seen string) func() error {
	return func() error {
		if dataIdentity(dataDir) != seen {
			return errDataChanged
		}
		// Recorded like every other erase: one stopped part-way is finished
		// by the next start. The restore or link removes the record once its
		// keystore is in place (endReplaceErase).
		if err := writeEraseRecord(dataDir, false); err != nil {
			return err
		}
		return resetDataIn(dataDir)
	}
}

// hasAccountData reports whether any of the data resetDataIn removes is
// present.
func hasAccountData(dataDir string) bool {
	for _, p := range accountDataFiles(dataDir) {
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	entries, err := os.ReadDir(filepath.Join(dataDir, "mls"))
	return err == nil && len(entries) > 0
}

// resetDataIn removes everything ResetIdentityIf erases except the keystore.
func resetDataIn(dataDir string) error {
	// Every item is tried, and what could not be removed is named: the user
	// is told exactly what is and is not gone.
	var left []string
	// From the one list (accountDataFiles), the device marker and its
	// temporary file held back for last (below).
	//
	// The remembered-peer cache in it is plaintext and outlives the keystore,
	// so leaving it would hand the new identity the old one's contact list —
	// and the first launch dials it, from the same address, announcing to
	// every one of those peers that the two identities are the same person.
	// That is the one thing starting over is for.
	marker := deviceMarkerPath(dataDir)
	var markers []string
	for _, p := range accountDataFiles(dataDir) {
		if p == marker || p == marker+".tmp" {
			markers = append(markers, p)
			continue
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			left = append(left, filepath.Base(p))
		}
		if err := eraseStep(filepath.Base(p)); err != nil {
			return err
		}
	}
	// MLS state directory. A failure here must stop a restore or link before
	// its new keystore lands beside part of the old account's group state.
	if err := os.RemoveAll(filepath.Join(dataDir, "mls")); err != nil {
		left = append(left, "mls")
	}
	if err := eraseStep("mls"); err != nil {
		return err
	}
	// Large files: ciphertext whose keys were in the database, but the
	// account's all the same.
	if err := os.RemoveAll(largeFilesDir(dataDir)); err != nil {
		left = append(left, "files")
	}
	// The Discord bridges this computer ran for the account's guilds, each a
	// profile of its own under bridges/<guild id>: the guild's id in its
	// name, the bridge's remembered peers in plaintext, downloads in flight,
	// and a bot token sealed under a passphrase that went with the database.
	if err := os.RemoveAll(hostedBridgesDir(dataDir)); err != nil {
		left = append(left, "bridges")
	}
	// The link journal: which devices this one was linked to, and when.
	if err := removeLinkJournal(dataDir); err != nil {
		left = append(left, linkLogName)
	}
	// The linked-device marker goes last, and only once everything else is
	// gone. It is the certificate saying "the account key signed FOR this
	// device key". The device key does not survive here — the next unlock
	// finds no device seed and mints a fresh one — so a marker left behind
	// after a complete erase describes a key this install no longer has: it
	// would come back in linked mode, offer that certificate as its MLS
	// credential, and be refused by every peer that binds a credential to the
	// connection it arrived on. But while any other data stays, so does the
	// marker: what is left must still read as a linked install, so a revoke
	// wipe that stopped half-way is finished at the next start, and a restore
	// over the remains asks rather than keeping a linked device's group state.
	for _, p := range markers {
		if len(left) > 0 {
			if _, err := os.Lstat(p); err == nil {
				left = append(left, filepath.Base(p))
			}
			continue
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			left = append(left, filepath.Base(p))
		}
		if err := eraseStep(filepath.Base(p)); err != nil {
			return err
		}
	}
	// Removals are entries in the data directory, and a power cut can undo
	// them until it is synced. This runs before a restored or linked
	// keystore is renamed into place, and without the sync the new account
	// could come up beside the old one's database or group state. The mls
	// directory is gone as a whole, so syncing the data directory that held
	// it is what makes that stick. Best effort: Windows cannot sync a
	// directory.
	_ = syncDataDir(dataDir)
	if len(left) > 0 {
		return &DataLeftError{Files: left}
	}
	return nil
}

// hostedBridgesDir is where the app keeps the profiles of the bridge
// children it runs (internal/bridge/discordhost.go).
func hostedBridgesDir(dataDir string) string { return filepath.Join(dataDir, "bridges") }

// syncDataDir is identity.SyncDir, a variable so a test can see it run.
var syncDataDir = identity.SyncDir

// RestoreIdentity writes a keystore reconstructed from a recovery phrase,
// sealed under passphrase. Guilds/history/mailbox are recovered afterwards by
// logging in and syncing. The caller must ensure no identity already exists.
func RestoreIdentity(dataDir, phrase, passphrase string) error {
	// Through the same gate as a restore over an account: data already here
	// is kept only if it is the phrase's account's, and otherwise asked about
	// and erased, never kept beside the restored account.
	return RestoreOverExisting(dataDir, phrase, passphrase, "")
}

// mlsDirIn returns the directory holding persistent MLS group state, creating
// it if needed.
func mlsDirIn(dataDir string) (string, error) {
	dir := filepath.Join(dataDir, "mls")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// ChangePassphrase re-seals the keystore in dataDir under next after proving
// current opens it and that it holds account, the signed-in one. See identity.ChangePassphrase for why a failure part-way
// leaves the old keystore readable.
func ChangePassphrase(dataDir string, account []byte, current, next string) error {
	return identity.ChangePassphraseOf(keystorePathIn(dataDir), account, current, next)
}

// DataWithoutKeystore reports, for the first screen, whether this device
// holds account data with no keystore (and no unfinished erase), whether a
// restore could keep it, and whether the install was linked
// (NoKeystoreKeepable). Not keepable does not mean linked: a never-linked
// install with no message to check a phrase against cannot be kept either.
// Until the user chooses, Start opens and creates nothing
// (ErrDataWithoutKeystore).
func DataWithoutKeystore(dataDir string) (stranded, keepable, linked bool) {
	if _, err := os.Lstat(keystorePathIn(dataDir)); err == nil || erasePendingIn(dataDir) || !hasAccountData(dataDir) {
		return false, false, false
	}
	keepable, linked = NoKeystoreKeepable(dataDir)
	return true, keepable, linked
}

// endReplaceErase removes the erase record a restore or link wrote
// (eraseIfUnchanged) once its new keystore is in place. A record left by a
// write that failed stays: what the erase began is finished at the next
// start.
func endReplaceErase(dataDir string, err error) {
	if err == nil && erasePendingIn(dataDir) {
		_ = removeEraseRecord(dataDir)
	}
}
