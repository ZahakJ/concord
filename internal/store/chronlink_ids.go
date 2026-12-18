package store

import (
	"database/sql"
	"fmt"
)

// Persona ids, commitments and forks of the link table
// (docs/MIGRATION-DISCORD.md 4.2 and 4.5).
//
//	link_bindings2 every (archive, kind, pid) and (archive, kind, slot) this
//	               device has accepted from a signer's table: the first one
//	               stands, and an edition that moves a pid to another slot,
//	               or puts another pid in a slot, is not taken
//	link_commits2  the first commitment accepted for each pid from a signer
//
// Both are kept per signer: only the effective owner's editions are taken,
// so the rule follows the owner, and a new owner starts afresh.
//	link_forks     two editions one signer made at one seq, as the record
//	               that proves it; the latest seq per guild
//
// As with every link record, the store decides nothing but the first-seen
// order, which it keeps in the transaction that stores the edition, so two
// arrivals cannot both claim a slot and no edition is stored unchecked.

func (s *Store) migrateChronLinkIDs() error {
	// The tables of the first cut of this file, never released, had no
	// signer; they are dropped rather than migrated.
	if _, err := s.db.Exec(`
DROP INDEX IF EXISTS link_bindings_slot;
DROP TABLE IF EXISTS link_bindings;
DROP TABLE IF EXISTS link_commits;
CREATE TABLE IF NOT EXISTS link_bindings2 (
  guild_id   TEXT NOT NULL,
  signer     TEXT NOT NULL,
  chronicle  TEXT NOT NULL,
  kind       TEXT NOT NULL,
  pid        TEXT NOT NULL,
  slot       TEXT NOT NULL,
  PRIMARY KEY (guild_id, signer, chronicle, kind, pid)
);
CREATE UNIQUE INDEX IF NOT EXISTS link_bindings2_slot ON link_bindings2 (guild_id, signer, chronicle, kind, slot);
CREATE TABLE IF NOT EXISTS link_commits2 (
  guild_id   TEXT NOT NULL,
  signer     TEXT NOT NULL,
  pid        TEXT NOT NULL,
  c          TEXT NOT NULL,
  PRIMARY KEY (guild_id, signer, pid)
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

// LinkBound is what the first-seen check of an edition needs: its signer,
// the archive its bindings are recorded for ("" records none and checks
// only the commitments), and the bindings and commitments it makes.
type LinkBound struct {
	Signer, Chronicle string
	Bindings          []LinkBinding
	Commits           []LinkCommit
}

// Reasons ReplaceLinkTableBound refuses an edition for.
const (
	BoundPidMoved   = "moves a persona id to another slot"
	BoundSlotTaken  = "puts another persona id in a slot"
	BoundCommitDiff = "changes a commitment"
)

// ReplaceLinkTableBound is ReplaceLinkTable with the first-seen rule of the
// persona ids, in one transaction: the edition is stored only if no pid it
// names is held by its signer in another slot, no slot holds another pid,
// and no pid another commitment; and the bindings and commitments it makes
// are recorded with it. reason says why an edition was refused for its
// bindings; ok false with reason "" is the table no longer being prevID.
func (s *Store) ReplaceLinkTableBound(r LinkTableRow, prevID string, b LinkBound) (ok bool, reason string, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, "", err
	}
	defer func() { _ = tx.Rollback() }()
	// What is already held is read once, and the edition is checked against
	// it in memory: a table carries thousands of bindings, nearly all of them
	// held since the edition before, and two lookups for each of them were
	// most of the cost of a publish.
	type kv struct{ kind, v string }
	slotOf, pidOf := map[kv]string{}, map[kv]string{}
	if b.Chronicle != "" && len(b.Bindings) > 0 {
		rows, err := tx.Query(`SELECT kind, pid, slot FROM link_bindings2 WHERE guild_id = ? AND signer = ? AND chronicle = ?`,
			r.GuildID, b.Signer, b.Chronicle)
		if err != nil {
			return false, "", err
		}
		for rows.Next() {
			var kind, pid, slot string
			if err := rows.Scan(&kind, &pid, &slot); err != nil {
				rows.Close()
				return false, "", err
			}
			slotOf[kv{kind, pid}] = slot
			pidOf[kv{kind, slot}] = pid
		}
		if err := rows.Close(); err != nil {
			return false, "", err
		}
		for _, x := range b.Bindings {
			if slot, ok := slotOf[kv{x.Kind, x.Pid}]; ok && slot != x.Slot {
				return false, BoundPidMoved, nil
			}
			if pid, ok := pidOf[kv{x.Kind, x.Slot}]; ok && pid != x.Pid {
				return false, BoundSlotTaken, nil
			}
		}
	}
	held := map[string]string{}
	if len(b.Commits) > 0 {
		rows, err := tx.Query(`SELECT pid, c FROM link_commits2 WHERE guild_id = ? AND signer = ?`, r.GuildID, b.Signer)
		if err != nil {
			return false, "", err
		}
		for rows.Next() {
			var pid, c string
			if err := rows.Scan(&pid, &c); err != nil {
				rows.Close()
				return false, "", err
			}
			held[pid] = c
		}
		if err := rows.Close(); err != nil {
			return false, "", err
		}
		for _, c := range b.Commits {
			if h, ok := held[c.Pid]; ok && h != c.C {
				return false, BoundCommitDiff, nil
			}
		}
	}
	var res sql.Result
	if prevID == "" {
		res, err = tx.Exec(`INSERT INTO link_tables (guild_id, table_id, signer, seq, raw) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(guild_id) DO NOTHING`, r.GuildID, r.TableID, r.Signer, int64(r.Seq), r.Raw)
	} else {
		res, err = tx.Exec(`UPDATE link_tables SET table_id = ?, signer = ?, seq = ?, raw = ? WHERE guild_id = ? AND table_id = ?`,
			r.TableID, r.Signer, int64(r.Seq), r.Raw, r.GuildID, prevID)
	}
	if err != nil {
		return false, "", fmt.Errorf("store: save link table: %w", err)
	}
	if n, e := res.RowsAffected(); e != nil || n == 0 {
		return false, "", nil
	}
	if b.Chronicle != "" && len(b.Bindings) > 0 {
		bind, err := tx.Prepare(`INSERT INTO link_bindings2 (guild_id, signer, chronicle, kind, pid, slot) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`)
		if err != nil {
			return false, "", err
		}
		defer bind.Close()
		for _, x := range b.Bindings {
			if _, ok := slotOf[kv{x.Kind, x.Pid}]; ok {
				continue // held already, with this slot (checked above)
			}
			if _, err := bind.Exec(r.GuildID, b.Signer, b.Chronicle, x.Kind, x.Pid, x.Slot); err != nil {
				return false, "", err
			}
		}
	}
	if len(b.Commits) > 0 {
		commit, err := tx.Prepare(`INSERT INTO link_commits2 (guild_id, signer, pid, c) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`)
		if err != nil {
			return false, "", err
		}
		defer commit.Close()
		for _, c := range b.Commits {
			if _, ok := held[c.Pid]; ok || c.C == "" {
				continue
			}
			if _, err := commit.Exec(r.GuildID, b.Signer, c.Pid, c.C); err != nil {
				return false, "", err
			}
		}
	}
	return true, "", tx.Commit()
}

// LinkCommitOf is the commitment held for pid from signer, or "".
func (s *Store) LinkCommitOf(guildID, signer, pid string) string {
	var c string
	_ = s.rd().QueryRow(`SELECT c FROM link_commits2 WHERE guild_id = ? AND signer = ? AND pid = ?`, guildID, signer, pid).Scan(&c)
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
