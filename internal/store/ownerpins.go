package store

import (
	"fmt"
	"strings"
)

// Owner pins (review O2) and declared bots (review L3).
//
// owner_pins holds every ownership handover (transfer_owner, claim_heir) a
// device has folded, from the first time it saw it. A later op by the same
// signer that would sort before a pinned one is a former owner rewriting the
// past, and is refused. Each pin also names the owner the handover dethroned
// (for a transfer its signer, for a claim the owner who named the heir): that
// account's authority ops dated before the pin are refused too, or a founder
// could undo an heir's claim with a ban signed afterwards and dated before it.
// owner_conflicts remembers that it happened, so the
// guild can say so.
//
// declared_bots holds every account that has said it is a bot. A declaration
// is not a mark (only the owner marks), but until the owner decides, a
// declared bot is left out where bots are kept out, across restarts.

func (s *Store) migrateOwnerPins() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS owner_pins (
  guild_id  TEXT NOT NULL,
  op_hash   TEXT NOT NULL,
  signer    TEXT NOT NULL,
  seq       INTEGER NOT NULL,
  t         INTEGER NOT NULL,
  PRIMARY KEY (guild_id, op_hash)
);
CREATE TABLE IF NOT EXISTS owner_conflicts (
  guild_id  TEXT PRIMARY KEY,
  at        INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS declared_bots (
  fingerprint TEXT PRIMARY KEY
)`); err != nil {
		return fmt.Errorf("store: migrate owner pins: %w", err)
	}
	// Settled: the user kept the owner this pin names, after a conflict.
	if _, err := s.db.Exec(`ALTER TABLE owner_pins ADD COLUMN settled INTEGER NOT NULL DEFAULT 0`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("store: migrate owner pins: %w", err)
	}
	// Dethroned: the owner the handover removed. "" on a pin stored before
	// the column: the service fills it in from the log on first load
	// (ownerpin.go, backfillDethronedLocked), DethronedUnknown when it cannot.
	if _, err := s.db.Exec(`ALTER TABLE owner_pins ADD COLUMN dethroned TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("store: migrate owner pins: %w", err)
	}
	return nil
}

// DethronedUnknown marks a pin from before the dethroned column whose
// dethroned owner the log could not name, so it is not looked for again.
const DethronedUnknown = "-"

// OwnerPin is one pinned handover.
type OwnerPin struct {
	GuildID, Hash, Signer string
	Seq                   uint64
	Time                  int64
	// Settled: the user kept this owner after a conflict; a later rewrite
	// against the pin is refused without asking again.
	Settled bool
	// Dethroned is the owner the handover removed ("" not known yet, on a pin
	// stored before the column; DethronedUnknown when the log cannot say).
	Dethroned string
}

// PinOwnerOp records a handover the first time it is folded.
func (s *Store) PinOwnerOp(p OwnerPin) error {
	_, err := s.db.Exec(`INSERT INTO owner_pins (guild_id, op_hash, signer, seq, t, dethroned) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		p.GuildID, p.Hash, p.Signer, int64(p.Seq), p.Time, p.Dethroned)
	return err
}

// SetOwnerPinDethroned fills in the dethroned owner of a pin stored before
// the column. A pin that already names one keeps it.
func (s *Store) SetOwnerPinDethroned(guildID, hash, dethroned string) error {
	_, err := s.db.Exec(`UPDATE owner_pins SET dethroned = ? WHERE guild_id = ? AND op_hash = ? AND dethroned = ''`, dethroned, guildID, hash)
	return err
}

// OwnerPins lists every pin.
func (s *Store) OwnerPins() ([]OwnerPin, error) {
	rows, err := s.rd().Query(`SELECT guild_id, op_hash, signer, seq, t, settled, dethroned FROM owner_pins`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OwnerPin
	for rows.Next() {
		var p OwnerPin
		var seq int64
		var settled int
		if err := rows.Scan(&p.GuildID, &p.Hash, &p.Signer, &seq, &p.Time, &settled, &p.Dethroned); err != nil {
			return nil, err
		}
		p.Seq = uint64(seq)
		p.Settled = settled != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

// NoteOwnerConflict records that a guild refused a rewritten handover.
func (s *Store) NoteOwnerConflict(guildID string, at int64) error {
	_, err := s.db.Exec(`INSERT INTO owner_conflicts (guild_id, at) VALUES (?, ?) ON CONFLICT(guild_id) DO UPDATE SET at=excluded.at`, guildID, at)
	return err
}

// OwnerConflicts lists the guilds that refused one, guild -> when (unix).
func (s *Store) OwnerConflicts() (map[string]int64, error) {
	rows, err := s.rd().Query(`SELECT guild_id, at FROM owner_conflicts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var g string
		var at int64
		if err := rows.Scan(&g, &at); err != nil {
			return nil, err
		}
		out[g] = at
	}
	return out, rows.Err()
}

// SettleOwnerConflict forgets a guild's conflict and marks every pin it has
// settled: the user kept the owner this device knew.
func (s *Store) SettleOwnerConflict(guildID string) error {
	if _, err := s.db.Exec(`UPDATE owner_pins SET settled = 1 WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM owner_conflicts WHERE guild_id = ?`, guildID)
	return err
}

// DeleteGuildOwnerPins drops a guild's pins and conflict, when it is left.
func (s *Store) DeleteGuildOwnerPins(guildID string) error {
	if _, err := s.db.Exec(`DELETE FROM owner_pins WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM owner_conflicts WHERE guild_id = ?`, guildID)
	return err
}

// SaveDeclaredBot records that an account said it is a bot.
func (s *Store) SaveDeclaredBot(fingerprint string) error {
	_, err := s.db.Exec(`INSERT INTO declared_bots (fingerprint) VALUES (?) ON CONFLICT DO NOTHING`, fingerprint)
	return err
}

// DeclaredBots lists the accounts that said they are bots.
func (s *Store) DeclaredBots() (map[string]bool, error) {
	rows, err := s.rd().Query(`SELECT fingerprint FROM declared_bots`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		out[f] = true
	}
	return out, rows.Err()
}
