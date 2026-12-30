package bridge

import (
	"errors"
	"fmt"
	"log"
	"strings"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/identity"
)

// CodedError is an error the UI must branch on rather than print. Its Code
// travels beside the message in the RPC envelope (see httpapi), so the shell
// never has to recognise an outcome by the wording of a sentence — wording
// changes, and a regex over it once told users their data had been erased
// when the core had merely restarted.
type CodedError struct {
	Code   string
	Msg    string
	Detail any
}

func (e *CodedError) Error() string     { return e.Msg }
func (e *CodedError) ErrorCode() string { return e.Code }
func (e *CodedError) ErrorDetail() any  { return e.Detail }

// Error codes the UI branches on.
const (
	CodeLocked              = "locked"                // no unlocked session; ask SessionState why
	CodeReplaceRefused      = "replace-refused"       // would erase the account on this device; detail says whose
	CodeWrongPassphrase     = "wrong-passphrase"      // the passphrase does not open this device's keystore
	CodePassphraseShort     = "passphrase-short"      // a new account's passphrase is under MinNewPassphrase characters
	CodeErasePending        = "erase-pending"         // erased; the keystore file itself goes at the next chance (not a failure)
	CodeDataWithoutKeystore = "data-without-keystore" // an account's data but no keystore: restore or start over; nothing was created
	CodeDeviceUnlinked      = "device-unlinked"       // the start finished erasing a device its account unlinked
	CodeEraseUnfinished     = "erase-unfinished"      // an erase could not remove some files; detail names them; the next start retries
	CodeConfirmWord         = "confirm-word"          // start over needs StartOverWord typed; nothing was deleted
	CodeConfirmStale        = "confirm-stale"         // the start-over confirmation is spent, expired, or for what the device held before; nothing was deleted
	CodeKeystoreBusy        = "keystore-busy"         // another window or process holds the keystore; nothing was deleted; try again
	CodeNotesArriving       = "notes-arriving"        // no Notes on this device yet; the account's is expected from another device for a few seconds more
	CodeAppLocked           = "app-locked"            // the App Lock gate is closed; a session is open behind it
	CodePersonalInvite      = "personal-invite"       // a personal invite was refused or waits for its host; detail.reason says which
)

// Why a running core has no session, for a window that had one. A fresh
// process is locked by construction, so "restarted" is what the core can say
// when nothing in THIS process ended the session.
const (
	LockRestarted = "restarted"  // the core started (crash, update, OS restart) and was never unlocked
	LockSignedOut = "signed-out" // someone signed out (another window, or this one)
	LockUnlinked  = "unlinked"   // the account unlinked this device and it erased itself
	// LockUnlinkedNotErased: the account unlinked this device, and erasing it
	// did not finish (something held its files, or the keystore lock, or its
	// device marker could not be read). It is tried again in the background
	// and at the next unlock.
	LockUnlinkedNotErased = "unlinked-not-erased"
	// LockUnlinkedReplaced: the account unlinked this device, but by the
	// time it came to erase itself another account had been restored or
	// linked here, so nothing was erased.
	LockUnlinkedReplaced = "unlinked-replaced"
	LockWiped            = "wiped" // "Delete everything on this device" ran
)

// unlinkedReason is the lock reason after this device was unlinked: erased,
// or not (erased is the erase's error, nil when it completed).
func unlinkedReason(erased error) string {
	if errors.Is(erased, appsvc.ErrDeviceUnlinkedReplaced) {
		return LockUnlinkedReplaced
	}
	if erased != nil {
		return LockUnlinkedNotErased
	}
	return LockUnlinked
}

// SessionView answers "what happened to my session?" for a window that just
// got CodeLocked.
type SessionView struct {
	Unlocked    bool   `json:"unlocked"`
	HasIdentity bool   `json:"hasIdentity"`
	Reason      string `json:"reason,omitempty"` // a Lock* value; "" while unlocked
	// Gated: a session is open behind the App Lock gate, and the page sees
	// nothing until the fingerprint opens it.
	Gated bool `json:"gated,omitempty"`
}

// SessionState reports whether a session is open and, if not, why not.
func (b *Bridge) SessionState() SessionView {
	b.mu.Lock()
	unlocked, reason := b.svc != nil, b.lockReason
	b.mu.Unlock()
	if !unlocked && reason == "" {
		// A fresh process: an unlink's erase still recorded on disk is the
		// reason, not a restart.
		if dir, err := appsvc.DataDir(); err == nil && appsvc.PendingEraseIsUnlink(dir) {
			reason = LockUnlinkedNotErased
		}
	}
	v := SessionView{Unlocked: unlocked, Gated: unlocked && b.Gated()}
	if has, err := b.HasIdentity(); err == nil {
		v.HasIdentity = has
	}
	if !unlocked {
		v.Reason = reason
		if v.Reason == "" {
			v.Reason = LockRestarted
		}
	}
	return v
}

// LockedAccount names the account on this device without unlocking it, for
// the lock screen and the flows that would replace it.
func (b *Bridge) LockedAccount() (appsvc.DeviceAccount, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return appsvc.DeviceAccount{}, err
	}
	return appsvc.LockedAccount(dir), nil
}

// PhraseCheck is what the forgot-passphrase restore shows before it does
// anything.
type PhraseCheck struct {
	// Match: none (nothing on the device), same, different or unknown.
	Match string `json:"match"`
	// KeepsData: restoring keeps this device's guilds and history.
	KeepsData bool `json:"keepsData"`
	// Device is the account on the device now.
	Device appsvc.DeviceAccount `json:"device"`
	// Incoming is the fingerprint of the phrase's account.
	Incoming string `json:"incoming"`
	// Confirm is what a confirmation to erase sends back with the typed
	// word: a single-use ticket for the incoming account over the keystore
	// the device holds now (app.ConfirmToken; see replaceconfirm.go). Empty
	// when restoring keeps the data or nothing is here.
	Confirm string `json:"confirm"`
}

// CheckRecoveryPhrase validates a recovery phrase and says what restoring it
// on this device would do. It changes nothing.
func (b *Bridge) CheckRecoveryPhrase(phrase string) (PhraseCheck, error) {
	seed, err := identity.SeedFromMnemonic(phrase)
	if err != nil {
		return PhraseCheck{}, errBadPhrase
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return PhraseCheck{}, err
	}
	id, err := identity.FromSeed(seed)
	if err != nil {
		return PhraseCheck{}, errBadPhrase
	}
	pc := PhraseCheck{
		Match:     appsvc.MatchDeviceAccount(dir, seed),
		KeepsData: appsvc.RestoreKeepsData(dir, seed),
		Device:    appsvc.LockedAccount(dir),
		Incoming:  id.Fingerprint(),
	}
	if !pc.KeepsData && pc.Match != appsvc.MatchNone {
		pc.Confirm = b.issueReplace(appsvc.ConfirmToken(dir, id.Fingerprint()))
	}
	return pc, nil
}

var errBadPhrase = errors.New("that recovery phrase isn't valid — check each word and their order")

// NoKeystoreView is the detail of a CodeDataWithoutKeystore error: what the
// lock screen may promise about the data (app.NoKeystoreKeepable).
type NoKeystoreView struct {
	// Keepable: restoring or re-linking this account's own phrase or device
	// keeps the data. Otherwise either erases it, after asking.
	Keepable bool `json:"keepable"`
	// Linked: the install joined its account by linking, which is why its
	// data cannot be kept.
	Linked bool `json:"linked"`
}

// ReplaceRefusal is the detail of a CodeReplaceRefused error.
type ReplaceRefusal struct {
	Match        string               `json:"match"`
	Device       appsvc.DeviceAccount `json:"device"`
	Incoming     string               `json:"incoming"`
	IncomingName string               `json:"incomingName,omitempty"`
	// Confirm is what the screen sends back, with the typed word, as its yes
	// to exactly this replacement: a single-use ticket standing for the
	// incoming account over the keystore shown (see replaceconfirm.go).
	Confirm string `json:"confirm"`
}

// codeReplaceLocked turns the app's refusal into the coded error the UI
// confirms on, with a fresh ticket for its yes. Called with b.mu held.
func (b *Bridge) codeReplaceLocked(err error) error {
	var r *appsvc.ReplaceRefusedError
	if errors.As(err, &r) {
		return &CodedError{
			Code: CodeReplaceRefused,
			Msg:  "this would erase the account on this device; confirm to continue",
			Detail: ReplaceRefusal{
				Match: r.Match, Device: r.Device, Incoming: r.Incoming, IncomingName: r.IncomingName,
				Confirm: b.issueReplaceLocked(r.Confirm),
			},
		}
	}
	return err
}

// ChangePassphrase re-seals this device's keystore under a new passphrase.
// Needs an unlocked session AND the current passphrase: an unlocked window
// left on a desk must not be enough to lock its owner out.
func (b *Bridge) ChangePassphrase(current, next string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	if strings.TrimSpace(next) == "" {
		return errors.New("choose a new passphrase")
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := appsvc.ChangePassphrase(dir, svc.PublicKey(), current, next); err != nil {
		if errors.Is(err, identity.ErrWrongPassphrase) {
			return wrongPassphrase()
		}
		if errors.Is(err, identity.ErrNotThisAccount) {
			return errors.New("the account stored on this device is no longer the one you're signed in as — another Concord window restored or linked a different one. Nothing was changed; sign out and check")
		}
		return err
	}
	return nil
}

// MinNewPassphrase is the fewest characters a new account's passphrase may
// have. Only a new account is held to it: an account made before the floor
// existed keeps opening with the passphrase it has.
const MinNewPassphrase = 8

func shortPassphrase() error {
	return &CodedError{Code: CodePassphraseShort, Msg: fmt.Sprintf("a new account's passphrase needs at least %d characters", MinNewPassphrase)}
}

func wrongPassphrase() error {
	return &CodedError{Code: CodeWrongPassphrase, Msg: "that passphrase didn't work"}
}

// RevealMnemonicWith returns the recovery phrase after re-checking the
// passphrase. The phrase IS the account — anyone who reads it can become you —
// so an unlocked window alone is not enough to show it.
func (b *Bridge) RevealMnemonicWith(passphrase string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return "", err
	}
	if !appsvc.VerifyPassphrase(dir, passphrase) {
		return "", wrongPassphrase()
	}
	return svc.Mnemonic()
}

// StartOverWord is what the user types to erase this device from the lock
// screen (start over, or erasing data found without its keystore).
const StartOverWord = "ERASE"

// StrandedView answers, before anything is unlocked, whether this device
// holds account data it can no longer open. Keepable: a restore from the
// recovery phrase opens it again; otherwise nobody can. Linked: the data was
// a linked device's. Not keepable is not linked: a never-linked install with
// no message to check a phrase against cannot be kept either.
type StrandedView struct {
	Stranded bool `json:"stranded"`
	Keepable bool `json:"keepable"`
	Linked   bool `json:"linked"`
}

// StrandedData is StrandedView for this device. While Stranded, Login opens
// and creates nothing; the first screen asks what happens to the data.
func (b *Bridge) StrandedData() (StrandedView, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return StrandedView{}, err
	}
	stranded, keepable, linked := appsvc.DataWithoutKeystore(dir)
	return StrandedView{Stranded: stranded, Keepable: keepable, Linked: linked}, nil
}

// EraseUnfinishedView names the files an erase could not remove.
type EraseUnfinishedView struct {
	Files []string `json:"files"`
}

// startError turns what Start refused with into what the screens act on.
func (b *Bridge) startError(err error) error {
	switch {
	case errors.Is(err, appsvc.ErrDeviceUnlinked):
		b.lockReason = LockUnlinked
		return &CodedError{Code: CodeDeviceUnlinked, Msg: "This device was unlinked from its account, so Concord erased everything it held: your identity, guilds and messages. Your other devices still have them, and nothing changed for anyone else. To use this device again, link it from one of your other devices."}
	case errors.Is(err, appsvc.ErrEraseUnfinished):
		if errors.Is(err, appsvc.ErrDeviceUnlinkedNotErased) {
			b.lockReason = LockUnlinkedNotErased
		}
		log.Printf("concord: %v", err)
		files := appsvc.LeftFiles(err)
		return &CodedError{Code: CodeEraseUnfinished, Msg: eraseUnfinishedMsg(files), Detail: EraseUnfinishedView{Files: files}}
	}
	return err
}

// eraseUnfinishedMsg is the held-file sentence (the UI says the same,
// lib/strandeddata.js).
func eraseUnfinishedMsg(files []string) string {
	what, them := "Some of its files are", "them"
	switch len(files) {
	case 0:
	case 1:
		what, them = "The file "+files[0]+" is", "it"
	default:
		what = "The files " + strings.Join(files, ", ") + " are"
	}
	return "Concord couldn't finish erasing this device. " + what + " still here, probably because another program is using " + them + ". Close any other Concord windows or restart the computer. Concord finishes erasing the next time it starts."
}
