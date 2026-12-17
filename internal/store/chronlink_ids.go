package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// Persona ids, commitments and forks of the link table
// (docs/MIGRATION-DISCORD.md 4.2 and 4.5).
//
//	link_bindings  every (archive, kind, pid) and (archive, kind, slot) this
//	               device has accepted from an owner's table: the first one
//	               stands, and an edition that moves a pid to another slot,
//	               or puts another pid in a slot, is not taken
//	link_commits   the first commitment accepted for each pid in a guild
//	link_forks     two editions one signer made at one seq, as the record
//	               that proves it; the latest seq per guild
//
// As with every link record, the store decides nothing but the first-seen
// order, which it keeps inside one transaction so two arrivals cannot both
// claim a slot.

func (s *Store) migrateChronLinkIDs() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS link_bindings (
  guild_id   TEXT NOT NULL,
  chronicle  TEXT NOT NULL,
  kind       TEXT NOT NULL,
  pid        TEXT NOT NULL,
  slot       TEXT NOT NULL,
  PRIMARY KEY (guild_id, chronicle, kind, pid)
);
CREATE UNIQUE INDEX IF NOT EXISTS link_bindings_slot ON link_bindings (guild_id, chronicle, kind, slot);
CREATE TABLE IF NOT EXISTS link_commits (
  guild_id   TEXT NOT NULL,
  pid        TEXT NOT NULL,
  c          TEXT NOT NULL,
  PRIMARY KEY (guild_id, pid)
);
CREATE TABLE IF NOT EXISTS link_forks (
  guild_id   TEXT PRIMARY KEY,
  signer     TEXT NOT NULL,
  seq        INTEGER NOT NULL,
  fork_id    TEXT NOT NULL,
  raw        BLOB NOT NULL
)`); err != nil {
		return fmt.Errorf("store: migrate chronlink ids: %w", err)
	}
	return nil
}

// LinkBinding is one pid in one slot of one archive.
type LinkBinding struct {
	Kind, Pid, Slot string
}

// LinkCommit is one pid's commitment.
type LinkCommit struct {
	Pid, C string
}

// NoteLinkBindings checks bindings and commits against what the guild holds
// and, if none disagrees, records the new ones, all in one transaction. It
// reports false, recording nothing, when any pid is held in another slot,
// any slot holds another pid, or any pid holds another commitment.
func (s *Store) NoteLinkBindings(guildID, chronicle string, bindings []LinkBinding, commits []LinkCommit) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, b := range bindings {
		var slot string
		err := tx.QueryRow(`SELECT slot FROM link_bindings WHERE guild_id = ? AND chronicle = ? AND kind = ? AND pid = ?`,
			guildID, chronicle, b.Kind, b.Pid).Scan(&slot)
		switch {
		case err == nil && slot != b.Slot:
			return false, nil
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return false, err
		}
		var pid string
		err = tx.QueryRow(`SELECT pid FROM link_bindings WHERE guild_id = ? AND chronicle = ? AND kind = ? AND slot = ?`,
			guildID, chronicle, b.Kind, b.Slot).Scan(&pid)
		switch {
		case err == nil && pid != b.Pid:
			return false, nil
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return false, err
		}
	}
	for _, c := range commits {
		var held string
		err := tx.QueryRow(`SELECT c FROM link_commits WHERE guild_id = ? AND pid = ?`, guildID, c.Pid).Scan(&held)
		switch {
		case err == nil && held != c.C:
			return false, nil
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return false, err
		}
	}
	for _, b := range bindings {
		if _, err := tx.Exec(`INSERT INTO link_bindings (guild_id, chronicle, kind, pid, slot) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			guildID, chronicle, b.Kind, b.Pid, b.Slot); err != nil {
			return false, err
		}
	}
	for _, c := range commits {
		if c.C == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO link_commits (guild_id, pid, c) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			guildID, c.Pid, c.C); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// LinkCommitOf is the commitment held for pid, or "".
func (s *Store) LinkCommitOf(guildID, pid string) string {
	var c string
	_ = s.rd().QueryRow(`SELECT c FROM link_commits WHERE guild_id = ? AND pid = ?`, guildID, pid).Scan(&c)
	return c
}

// LinkForkRow is a guild's held fork record.
type LinkForkRow struct {
	GuildID, Signer, ForkID string
	Seq                     uint64
	Raw                     []byte
}

// SaveLinkFork keeps r if the guild holds no fork, or one at a lower seq or
// from another signer. It reports whether r was stored.
func (s *Store) SaveLinkFork(r LinkForkRow) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO link_forks (guild_id, signer, seq, fork_id, raw) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(guild_id) DO UPDATE SET signer = excluded.signer, seq = excluded.seq, fork_id = excluded.fork_id, raw = excluded.raw
		WHERE link_forks.signer != excluded.signer OR excluded.seq > link_forks.seq`,
		r.GuildID, r.Signer, int64(r.Seq), r.ForkID, r.Raw)
	if err != nil {
		return false, fmt.Errorf("store: save link fork: %w", err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, nil
}

// LinkFork is the guild's held fork record, or ok=false.
func (s *Store) LinkFork(guildID string) (LinkForkRow, bool) {
	var r LinkForkRow
	var seq int64
	err := s.rd().QueryRow(`SELECT guild_id, signer, seq, fork_id, raw FROM link_forks WHERE guild_id = ?`, guildID).
		Scan(&r.GuildID, &r.Signer, &seq, &r.ForkID, &r.Raw)
	if err != nil {
		return LinkForkRow{}, false
	}
	r.Seq = uint64(seq)
	return r, true
}

// LinkTableID is the content id of the guild's stored table, without its
// bytes, or ok=false: what a cached view is checked against.
func (s *Store) LinkTableID(guildID string) (string, bool) {
	var id string
	if err := s.rd().QueryRow(`SELECT table_id FROM link_tables WHERE guild_id = ?`, guildID).Scan(&id); err != nil {
		return "", false
	}
	return id, true
}
