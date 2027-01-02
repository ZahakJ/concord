package store

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// The Discord bridge's records (docs/DISCORD-BRIDGE.md 1.3, 3.1, 3.2).
//
// bridge_policies holds, per guild and network, the newest owner-signed policy
// this device accepted, as the exact bytes that arrived: the signature covers
// those bytes, and every load verifies them again (app/bridgepolicy.go).
//
// bridge_personas holds, per guild, network and persona id, the newest
// bridge-signed persona record, raw for the same reason. signer is the bridge
// key that signed it, so a persona outlives nothing: when the policy names a
// different bridge, the records the old one signed stop being read.
//
// message_origins holds a mirrored message's origin field (app/mirror.go) by
// message id, sealed at rest under the body key like the body itself. It is
// the claim the sender made, kept as it arrived; whether a client honours it
// is decided at the moment of drawing, against the policy in force then. A
// table of its own rather than a column on messages, so the rows of every
// guild without a bridge are byte for byte what they were (the secure-delete
// guarantees are measured on those rows), and triggers drop an origin with
// its message: when the row is deleted, pruned or tombstoned.

// MaxOriginBytes bounds a stored origin. The field is a handful of short
// strings and a signature; anything larger is not an origin.
const MaxOriginBytes = 1024

func (s *Store) migrateBridge() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS bridge_policies (
  guild_id  TEXT NOT NULL,
  net       TEXT NOT NULL,
  seq       INTEGER NOT NULL,
  raw       BLOB NOT NULL,
  PRIMARY KEY (guild_id, net)
);
CREATE TABLE IF NOT EXISTS bridge_personas (
  guild_id  TEXT NOT NULL,
  net       TEXT NOT NULL,
  pid       TEXT NOT NULL,
  seq       INTEGER NOT NULL,
  signer    BLOB NOT NULL,
  raw       BLOB NOT NULL,
  dg        TEXT NOT NULL,
  at        INTEGER NOT NULL,
  PRIMARY KEY (guild_id, net, pid)
);
CREATE TABLE IF NOT EXISTS bridge_policy_seqs (
  guild_id  TEXT NOT NULL,
  net       TEXT NOT NULL,
  signer    TEXT NOT NULL,
  seq       INTEGER NOT NULL,
  PRIMARY KEY (guild_id, net, signer)
);
CREATE TABLE IF NOT EXISTS mirror_pool (
  guild    TEXT NOT NULL,
  blob_id  TEXT NOT NULL,
  size     INTEGER NOT NULL,
  at       INTEGER NOT NULL,
  PRIMARY KEY (guild, blob_id)
);
CREATE INDEX IF NOT EXISTS idx_mirror_pool_at ON mirror_pool(guild, at);
CREATE TABLE IF NOT EXISTS mirror_skipped (
  guild    TEXT NOT NULL,
  net      TEXT NOT NULL,
  room     TEXT NOT NULL,
  mid      TEXT NOT NULL,
  ref      TEXT NOT NULL,
  name     TEXT NOT NULL,
  size     INTEGER NOT NULL,
  reason   TEXT NOT NULL,
  at       INTEGER NOT NULL,
  PRIMARY KEY (guild, net, mid, ref)
);
CREATE INDEX IF NOT EXISTS idx_mirror_skipped_at ON mirror_skipped(guild, at);
CREATE TABLE IF NOT EXISTS mirror_budget (
  guild    TEXT NOT NULL,
  day      TEXT NOT NULL,
  author   TEXT NOT NULL,
  bytes    INTEGER NOT NULL,
  PRIMARY KEY (guild, day, author)
);
CREATE TABLE IF NOT EXISTS mirror_secrets (
  name    TEXT PRIMARY KEY,
  sealed  BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS mirror_cursor (
  guild   TEXT NOT NULL,
  net     TEXT NOT NULL,
  room    TEXT NOT NULL,
  cursor  TEXT NOT NULL,
  PRIMARY KEY (guild, net, room)
);
CREATE TABLE IF NOT EXISTS mirror_sent (
  guild    TEXT NOT NULL,
  net      TEXT NOT NULL,
  mid      TEXT NOT NULL,
  room     TEXT NOT NULL,
  edited   INTEGER NOT NULL DEFAULT 0,
  deleted  INTEGER NOT NULL DEFAULT 0,
  at       INTEGER NOT NULL,
  files    BLOB,
  PRIMARY KEY (guild, net, mid)
);
CREATE INDEX IF NOT EXISTS idx_mirror_sent_room ON mirror_sent(guild, net, room);
CREATE TABLE IF NOT EXISTS mirror_state (
  guild    TEXT NOT NULL,
  net      TEXT NOT NULL,
  mid      TEXT NOT NULL,
  room     TEXT NOT NULL,
  state    TEXT NOT NULL,
  pinned   INTEGER NOT NULL DEFAULT 0,
  at       INTEGER NOT NULL,
  PRIMARY KEY (guild, net, mid)
);
CREATE INDEX IF NOT EXISTS idx_mirror_state_pinned ON mirror_state(guild, net, room, pinned);
CREATE TABLE IF NOT EXISTS bridge_persona_names (
  guild_id TEXT NOT NULL,
  net      TEXT NOT NULL,
  pid      TEXT NOT NULL,
  old      TEXT NOT NULL,
  new      TEXT NOT NULL,
  at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bridge_persona_names ON bridge_persona_names(guild_id, at);
CREATE TABLE IF NOT EXISTS message_tallies (
  id   TEXT PRIMARY KEY,
  t    INTEGER NOT NULL,
  enc  BLOB NOT NULL
);
CREATE TRIGGER IF NOT EXISTS message_tallies_on_delete AFTER DELETE ON messages
BEGIN
  DELETE FROM message_tallies WHERE id = OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS message_tallies_on_tombstone AFTER UPDATE OF deleted ON messages
WHEN NEW.deleted != 0
BEGIN
  DELETE FROM message_tallies WHERE id = NEW.id;
END;
CREATE TABLE IF NOT EXISTS bridge_status (
  guild_id  TEXT PRIMARY KEY,
  at        INTEGER NOT NULL,
  raw       BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS message_origins (
  id   TEXT PRIMARY KEY,
  enc  BLOB NOT NULL
);
CREATE TRIGGER IF NOT EXISTS message_origins_on_delete AFTER DELETE ON messages
BEGIN
  DELETE FROM message_origins WHERE id = OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS message_origins_on_tombstone AFTER UPDATE OF deleted ON messages
WHEN NEW.deleted != 0
BEGIN
  DELETE FROM message_origins WHERE id = NEW.id;
END`); err != nil {
		return fmt.Errorf("store: migrate bridge: %w", err)
	}
	return nil
}

// writeOrigin stores a new row's origin, sealed. A tombstone keeps none: the
// claim goes with the words it was about.
func (s *Store) writeOrigin(q querier, m domain.Message) error {
	if len(m.Origin) == 0 || m.Deleted || len(m.Origin) > MaxOriginBytes {
		return nil
	}
	enc, err := s.sealBlob(m.Origin)
	if err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO message_origins (id, enc) VALUES (?, ?) ON CONFLICT(id) DO NOTHING`, m.ID, enc)
	return err
}

// AddMessageOrigin gives a row we already hold the origin a later copy of it
// carried, when the row has none. The row must be the same message: same id,
// channel, sender and timestamp. The caller has checked the origin's signature
// against that sender; this only refuses to overwrite.
func (s *Store) AddMessageOrigin(m domain.Message) (bool, error) {
	if len(m.Origin) == 0 || len(m.Origin) > MaxOriginBytes {
		return false, nil
	}
	enc, err := s.sealBlob(m.Origin)
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`INSERT INTO message_origins (id, enc)
		SELECT id, ? FROM messages WHERE id = ? AND channel_id = ? AND sender = ? AND sent = ? AND deleted = 0
		ON CONFLICT(id) DO NOTHING`,
		enc, m.ID, m.ChannelID, m.Sender, m.Sent.UnixNano())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MessageOrigins returns the stored origin of each of ids that has one.
func (s *Store) MessageOrigins(ids []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for len(ids) > 0 {
		n := min(len(ids), 400)
		batch := ids[:n]
		ids = ids[n:]
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		rows, err := s.db.Query(`SELECT id, enc FROM message_origins WHERE id IN (?`+
			strings.Repeat(",?", len(batch)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var enc []byte
			if err := rows.Scan(&id, &enc); err != nil {
				rows.Close()
				return nil, err
			}
			if raw, err := s.openBlob(enc); err == nil {
				out[id] = raw
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// BridgePolicyRow is one stored policy.
type BridgePolicyRow struct {
	GuildID, Net string
	Seq          int64
	Raw          []byte
}

// BridgePolicy returns the stored policy for a guild and network.
func (s *Store) BridgePolicy(guildID, net string) (BridgePolicyRow, bool, error) {
	r := BridgePolicyRow{GuildID: guildID, Net: net}
	err := s.db.QueryRow(`SELECT seq, raw FROM bridge_policies WHERE guild_id = ? AND net = ?`, guildID, net).Scan(&r.Seq, &r.Raw)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	return r, true, nil
}

// BridgePolicies returns every stored policy of a guild.
func (s *Store) BridgePolicies(guildID string) ([]BridgePolicyRow, error) {
	rows, err := s.db.Query(`SELECT net, seq, raw FROM bridge_policies WHERE guild_id = ? ORDER BY net`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BridgePolicyRow
	for rows.Next() {
		r := BridgePolicyRow{GuildID: guildID}
		if err := rows.Scan(&r.Net, &r.Seq, &r.Raw); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReplaceBridgePolicy stores r if it is what the caller decided should be
// current: prevSeq and prevRaw name the row it replaces (prevRaw nil: none).
// Compare-and-swap, so two policies arriving at once on two lanes cannot both
// win.
func (s *Store) ReplaceBridgePolicy(r BridgePolicyRow, prevRaw []byte) (bool, error) {
	var res sql.Result
	var err error
	if prevRaw == nil {
		res, err = s.db.Exec(`INSERT INTO bridge_policies (guild_id, net, seq, raw) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			r.GuildID, r.Net, r.Seq, r.Raw)
	} else {
		res, err = s.db.Exec(`UPDATE bridge_policies SET seq = ?, raw = ? WHERE guild_id = ? AND net = ? AND raw = ?`,
			r.Seq, r.Raw, r.GuildID, r.Net, prevRaw)
	}
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// BridgePersonaRow is one stored persona record.
type BridgePersonaRow struct {
	GuildID, Net, PID string
	Seq               int64
	Signer            []byte
	Raw               []byte
	DG                string // the record's sync digest, computed by the caller
	At                int64  // unix seconds this device stored it
}

// BridgePersona returns one stored persona.
func (s *Store) BridgePersona(guildID, net, pid string) (BridgePersonaRow, bool, error) {
	r := BridgePersonaRow{GuildID: guildID, Net: net, PID: pid}
	err := s.db.QueryRow(`SELECT seq, signer, raw, at FROM bridge_personas WHERE guild_id = ? AND net = ? AND pid = ?`,
		guildID, net, pid).Scan(&r.Seq, &r.Signer, &r.Raw, &r.At)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	return r, true, nil
}

// BridgePersonas returns a guild's persona records, newest first, at most
// limit of them (limit <= 0: all).
func (s *Store) BridgePersonas(guildID string, limit int) ([]BridgePersonaRow, error) {
	q := `SELECT net, pid, seq, signer, raw, at FROM bridge_personas WHERE guild_id = ? ORDER BY at DESC, pid`
	args := []any{guildID}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BridgePersonaRow
	for rows.Next() {
		r := BridgePersonaRow{GuildID: guildID}
		if err := rows.Scan(&r.Net, &r.PID, &r.Seq, &r.Signer, &r.Raw, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// NoteBridgePolicySeq remembers the highest policy seq seen from signer (a
// fingerprint), whether or not that edition was taken.
func (s *Store) NoteBridgePolicySeq(guildID, net, signer string, seq int64) error {
	_, err := s.db.Exec(`INSERT INTO bridge_policy_seqs (guild_id, net, signer, seq) VALUES (?, ?, ?, ?)
		ON CONFLICT(guild_id, net, signer) DO UPDATE SET seq = excluded.seq WHERE excluded.seq > bridge_policy_seqs.seq`,
		guildID, net, signer, seq)
	return err
}

// BridgePolicySeqSeen is the highest policy seq seen from signer, or 0.
func (s *Store) BridgePolicySeqSeen(guildID, net, signer string) (int64, error) {
	var n int64
	err := s.db.QueryRow(`SELECT seq FROM bridge_policy_seqs WHERE guild_id = ? AND net = ? AND signer = ?`, guildID, net, signer).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// EvictBridgePersonaNotBy deletes the oldest persona record of a guild that
// none of keep signed, and reports whether there was one: room for the bridge
// in force when a former bridge's records fill the cap.
func (s *Store) EvictBridgePersonaNotBy(guildID string, keep [][]byte) (bool, error) {
	q := `SELECT rowid, signer FROM bridge_personas WHERE guild_id = ? ORDER BY at, rowid`
	rows, err := s.db.Query(q, guildID)
	if err != nil {
		return false, err
	}
	var victim int64 = -1
	for rows.Next() {
		var id int64
		var signer []byte
		if err := rows.Scan(&id, &signer); err != nil {
			rows.Close()
			return false, err
		}
		kept := false
		for _, k := range keep {
			if bytes.Equal(k, signer) {
				kept = true
				break
			}
		}
		if !kept {
			victim = id
			break
		}
	}
	rows.Close()
	if victim < 0 {
		return false, rows.Err()
	}
	_, err = s.db.Exec(`DELETE FROM bridge_personas WHERE rowid = ?`, victim)
	return err == nil, err
}

// CountBridgePersonas is how many persona records a guild holds.
func (s *Store) CountBridgePersonas(guildID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM bridge_personas WHERE guild_id = ?`, guildID).Scan(&n)
	return n, err
}

// SaveBridgePersona stores r when it is newer than the record held for the
// same persona, or when none is held. A record signed by a different key than
// the one held replaces it whatever its seq: the caller has checked that r's
// signer is the bridge in force, so the held one is a former bridge's, and a
// new bridge numbers its records from its own start.
func (s *Store) SaveBridgePersona(r BridgePersonaRow) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO bridge_personas (guild_id, net, pid, seq, signer, raw, dg, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(guild_id, net, pid) DO UPDATE SET seq = excluded.seq, signer = excluded.signer, raw = excluded.raw, dg = excluded.dg, at = excluded.at
		WHERE excluded.seq > bridge_personas.seq OR excluded.signer != bridge_personas.signer`,
		r.GuildID, r.Net, r.PID, r.Seq, r.Signer, r.Raw, r.DG, r.At)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SeedBridgePersonasForTest stores persona records in one transaction, as
// SaveBridgePersona would one at a time. Tests only: filling a guild to the
// persona cap one commit at a time is minutes under the race detector.
func (s *Store) SeedBridgePersonasForTest(rows []BridgePersonaRow) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`INSERT INTO bridge_personas (guild_id, net, pid, seq, signer, raw, dg, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, r := range rows {
		if _, err := st.Exec(r.GuildID, r.Net, r.PID, r.Seq, r.Signer, r.Raw, r.DG, r.At); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PersonaDigest is one persona record's sync digest, without the record.
type PersonaDigest struct{ PID, DG string }

// BridgePersonaDigests lists the digest of every persona record a guild
// holds: what a sync request inventories, at a few dozen bytes a persona.
func (s *Store) BridgePersonaDigests(guildID string) ([]PersonaDigest, error) {
	rows, err := s.db.Query(`SELECT pid, dg FROM bridge_personas WHERE guild_id = ? ORDER BY pid`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PersonaDigest
	for rows.Next() {
		var d PersonaDigest
		if err := rows.Scan(&d.PID, &d.DG); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// BridgePersonasWithPrefix returns the raw persona records of a guild whose
// pid starts with one of prefixes: the sync buckets a requester lacks.
func (s *Store) BridgePersonasWithPrefix(guildID string, prefixes []string) ([][]byte, error) {
	var out [][]byte
	for _, p := range prefixes {
		rows, err := s.db.Query(`SELECT raw FROM bridge_personas WHERE guild_id = ? AND substr(pid, 1, ?) = ? ORDER BY pid`,
			guildID, len(p), p)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, raw)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// BridgeStatusRow is the newest bridge status held for a guild, raw.
type BridgeStatusRow struct {
	GuildID string
	At      int64
	Raw     []byte
}

// SaveBridgeStatus keeps r in place of the one held. Which is newer, and
// whose counts, the app decides (app/bridgestatus.go).
func (s *Store) SaveBridgeStatus(r BridgeStatusRow) error {
	_, err := s.db.Exec(`INSERT INTO bridge_status (guild_id, at, raw) VALUES (?, ?, ?)
		ON CONFLICT(guild_id) DO UPDATE SET at = excluded.at, raw = excluded.raw`,
		r.GuildID, r.At, r.Raw)
	return err
}

// BridgeStatus returns the status held for a guild.
func (s *Store) BridgeStatus(guildID string) (BridgeStatusRow, bool, error) {
	r := BridgeStatusRow{GuildID: guildID}
	err := s.db.QueryRow(`SELECT at, raw FROM bridge_status WHERE guild_id = ?`, guildID).Scan(&r.At, &r.Raw)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// ---- the bridge process's own state (docs/DISCORD-BRIDGE.md 4.1) ----
//
// Only a bridge's data directory has rows here. mirror_secrets holds the
// bot token and the bridge's keys, each sealed under the body key and bound
// to its name, so a sealed value moved under another name does not open.
// mirror_cursor is, per remote room, the id of the last remote message fully
// applied; mirror_sent, per remote message, the edit time last applied and
// whether it was deleted.

// SetMirrorSecret seals v under the store's key and keeps it as name.
func (s *Store) SetMirrorSecret(name string, v []byte) error {
	b := make([]byte, 0, len(name)+1+len(v))
	sealed, err := s.sealBlob(append(append(append(b, name...), 0), v...))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO mirror_secrets (name, sealed) VALUES (?, ?)
		ON CONFLICT(name) DO UPDATE SET sealed = excluded.sealed`, name, sealed)
	return err
}

// MirrorSecret opens the secret kept as name.
func (s *Store) MirrorSecret(name string) ([]byte, bool, error) {
	var sealed []byte
	err := s.db.QueryRow(`SELECT sealed FROM mirror_secrets WHERE name = ?`, name).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	b, err := s.openBlob(sealed)
	if err != nil {
		return nil, false, err
	}
	n, v, ok := bytes.Cut(b, []byte{0})
	if !ok || string(n) != name {
		return nil, false, fmt.Errorf("store: mirror secret %q is sealed under another name", name)
	}
	return v, true, nil
}

// DeleteMirrorSecret erases a secret. Absent is not an error. The page is
// zeroed (secure_delete), and the write-ahead log, which still holds its
// sealed copy, is written back and truncated (CheckpointDeletes).
func (s *Store) DeleteMirrorSecret(name string) error {
	res, err := s.db.Exec(`DELETE FROM mirror_secrets WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.CheckpointDeletes()
	}
	return nil
}

// MirrorCursor is a room's cursor, "" when none is set.
func (s *Store) MirrorCursor(guild, net, room string) (string, error) {
	var c string
	err := s.db.QueryRow(`SELECT cursor FROM mirror_cursor WHERE guild = ? AND net = ? AND room = ?`, guild, net, room).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return c, err
}

// SetMirrorCursor sets a room's cursor outright: the start of a mirror (4.4).
func (s *Store) SetMirrorCursor(guild, net, room, cursor string) error {
	_, err := s.db.Exec(`INSERT INTO mirror_cursor (guild, net, room, cursor) VALUES (?, ?, ?, ?)
		ON CONFLICT(guild, net, room) DO UPDATE SET cursor = excluded.cursor`, guild, net, room, cursor)
	return err
}

// MirrorSentRow is what was last applied for one remote message.
type MirrorSentRow struct {
	Guild          string
	Net, Mid, Room string
	Edited         int64 // unix milliseconds of the edit applied; 0 for none
	Deleted        bool
	At             int64 // unix seconds the row was written
	// Files is what stands for the message's files in its body: their
	// tokens, and the lines for those not mirrored. An edit keeps them
	// (review 22, F3). Sealed at rest: a token carries its blob's key.
	Files string
}

// MirrorSent returns the row for a remote message.
func (s *Store) MirrorSent(guild, net, mid string) (MirrorSentRow, bool, error) {
	r := MirrorSentRow{Guild: guild, Net: net, Mid: mid}
	var del int
	var files []byte
	err := s.db.QueryRow(`SELECT room, edited, deleted, at, files FROM mirror_sent WHERE guild = ? AND net = ? AND mid = ?`, guild, net, mid).
		Scan(&r.Room, &r.Edited, &del, &r.At, &files)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	r.Deleted = del != 0
	if len(files) > 0 {
		b, err := s.openBlob(files)
		if err != nil {
			return r, false, err
		}
		r.Files = string(b)
	}
	return r, true, nil
}

// MirrorSentInRoom returns the rows of a room whose remote ids are after
// after and at or before upto, both decimal ids compared as numbers. The
// files are left out: the re-check (4.5) reads only edit times and deletes.
func (s *Store) MirrorSentInRoom(guild, net, room, after, upto string) ([]MirrorSentRow, error) {
	rows, err := s.db.Query(`SELECT mid, edited, deleted, at FROM mirror_sent
		WHERE guild = ? AND net = ? AND room = ?
		  AND (length(mid) > length(?) OR (length(mid) = length(?) AND mid > ?))
		  AND (length(mid) < length(?) OR (length(mid) = length(?) AND mid <= ?))`,
		guild, net, room, after, after, after, upto, upto, upto)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MirrorSentRow
	for rows.Next() {
		r := MirrorSentRow{Guild: guild, Net: net, Room: room}
		var del int
		if err := rows.Scan(&r.Mid, &r.Edited, &del, &r.At); err != nil {
			return nil, err
		}
		r.Deleted = del != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// MirrorCommit records r and, when cursor is not "", moves r.Room's cursor
// to it, in one transaction: the last step of applying a remote event
// (4.3), so a crash before it replays the event and one after it does not.
// A row once deleted stays deleted, and an edit time never goes back.
func (s *Store) MirrorCommit(r MirrorSentRow, cursor string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	del := 0
	if r.Deleted {
		del = 1
	}
	var files []byte
	if r.Files != "" {
		if files, err = s.sealBlob([]byte(r.Files)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO mirror_sent (guild, net, mid, room, edited, deleted, at, files) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(guild, net, mid) DO UPDATE SET
		  edited = max(mirror_sent.edited, excluded.edited),
		  deleted = max(mirror_sent.deleted, excluded.deleted),
		  at = excluded.at,
		  files = COALESCE(excluded.files, mirror_sent.files)`,
		r.Guild, r.Net, r.Mid, r.Room, r.Edited, del, r.At, files); err != nil {
		return err
	}
	if cursor != "" {
		if _, err := tx.Exec(`INSERT INTO mirror_cursor (guild, net, room, cursor) VALUES (?, ?, ?, ?)
			ON CONFLICT(guild, net, room) DO UPDATE SET cursor = excluded.cursor`, r.Guild, r.Net, r.Room, cursor); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PruneMirrorSent drops rows written before cutoff (unix seconds): past the
// re-check window nothing depends on them, ids being derived (4.1). A row
// that holds a message's file lines is kept, so an edit however late keeps
// the files.
func (s *Store) PruneMirrorSent(cutoff int64) error {
	_, err := s.db.Exec(`DELETE FROM mirror_sent WHERE at < ? AND files IS NULL`, cutoff)
	return err
}

// ---- mirrored files (docs/DISCORD-BRIDGE.md 6.2, 6.3) ----

// AddMirrorPoolBlob records a blob the bridge sealed for guild, and holds
// the pool under max bytes by unpinning its oldest blobs: they then live
// under ordinary cache rules. It returns how many were unpinned. max <= 0
// is no limit.
func (s *Store) AddMirrorPoolBlob(guild, blobID string, size, at, max int64) (int, error) {
	if _, err := s.db.Exec(`INSERT INTO mirror_pool (guild, blob_id, size, at) VALUES (?, ?, ?, ?)
		ON CONFLICT(guild, blob_id) DO NOTHING`, guild, blobID, size, at); err != nil {
		return 0, err
	}
	if max <= 0 {
		return 0, nil
	}
	unpinned := 0
	for {
		var total int64
		if err := s.db.QueryRow(`SELECT COALESCE(SUM(size), 0) FROM mirror_pool WHERE guild = ?`, guild).Scan(&total); err != nil {
			return unpinned, err
		}
		if total <= max {
			return unpinned, nil
		}
		var oldest string
		if err := s.db.QueryRow(`SELECT blob_id FROM mirror_pool WHERE guild = ? ORDER BY at ASC, rowid ASC LIMIT 1`, guild).Scan(&oldest); err != nil {
			return unpinned, err
		}
		if oldest == blobID {
			return unpinned, nil // the newest alone is over: it stays pinned
		}
		if err := s.PinAttachment(oldest, false); err != nil {
			return unpinned, err
		}
		if _, err := s.db.Exec(`DELETE FROM mirror_pool WHERE guild = ? AND blob_id = ?`, guild, oldest); err != nil {
			return unpinned, err
		}
		unpinned++
	}
}

// MirrorPoolSize is the bytes pinned in a guild's mirror pool.
func (s *Store) MirrorPoolSize(guild string) (int64, error) {
	var total int64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(size), 0) FROM mirror_pool WHERE guild = ?`, guild).Scan(&total)
	return total, err
}

// MirrorSkip is a file not mirrored, and why: over-cap, budget, disk-full,
// failed, refused.
type MirrorSkip struct {
	Guild, Net, Room, Mid, Ref string
	Name                       string
	Size                       int64
	Reason                     string
	At                         int64
}

// MaxMirrorSkipped bounds a guild's skipped list, and MirrorSkippedKeep is
// how long a row is kept: Discord's file links expire long before (F4).
const (
	MaxMirrorSkipped  = 10000
	MirrorSkippedKeep = 30 * 24 * 3600
)

// AddMirrorSkipped lists a file not mirrored, for Fetch skipped files. The
// list keeps the newest MaxMirrorSkipped rows of a guild, none older than
// MirrorSkippedKeep.
func (s *Store) AddMirrorSkipped(k MirrorSkip) error {
	if _, err := s.db.Exec(`INSERT INTO mirror_skipped (guild, net, room, mid, ref, name, size, reason, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(guild, net, mid, ref) DO UPDATE SET reason = excluded.reason, at = excluded.at`,
		k.Guild, k.Net, k.Room, k.Mid, k.Ref, k.Name, k.Size, k.Reason, k.At); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM mirror_skipped WHERE guild = ? AND at < ?`, k.Guild, k.At-MirrorSkippedKeep); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM mirror_skipped WHERE rowid IN (
		SELECT rowid FROM mirror_skipped WHERE guild = ? ORDER BY at ASC, rowid ASC
		LIMIT max(0, (SELECT COUNT(*) FROM mirror_skipped WHERE guild = ?) - ?))`,
		k.Guild, k.Guild, MaxMirrorSkipped)
	return err
}

// MirrorSkipped lists a guild's skipped files, oldest first.
func (s *Store) MirrorSkipped(guild string) ([]MirrorSkip, error) {
	rows, err := s.db.Query(`SELECT net, room, mid, ref, name, size, reason, at FROM mirror_skipped
		WHERE guild = ? ORDER BY at, mid, ref`, guild)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MirrorSkip
	for rows.Next() {
		k := MirrorSkip{Guild: guild}
		if err := rows.Scan(&k.Net, &k.Room, &k.Mid, &k.Ref, &k.Name, &k.Size, &k.Reason, &k.At); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// AddMirrorBytes counts n bytes downloaded for guild on day (YYYY-MM-DD,
// UTC) for one author (an opaque persona id).
func (s *Store) AddMirrorBytes(guild, day, author string, n int64) error {
	if _, err := s.db.Exec(`INSERT INTO mirror_budget (guild, day, author, bytes) VALUES (?, ?, ?, ?)
		ON CONFLICT(guild, day, author) DO UPDATE SET bytes = bytes + excluded.bytes`, guild, day, author, n); err != nil {
		return err
	}
	// Days past are of no use.
	_, err := s.db.Exec(`DELETE FROM mirror_budget WHERE guild = ? AND day < ?`, guild, day)
	return err
}

// MirrorBytes is the bytes downloaded for guild on day, in all and for one
// author.
func (s *Store) MirrorBytes(guild, day, author string) (total, mine int64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(SUM(bytes), 0), COALESCE(SUM(CASE WHEN author = ? THEN bytes END), 0)
		FROM mirror_budget WHERE guild = ? AND day = ?`, author, guild, day).Scan(&total, &mine)
	return total, mine, err
}

// ---- the state of mirrored messages: reaction counts and pins (3.4) ----

// SetMessageTally keeps a mirrored message's tally, sealed, when t (the
// tally's time, unix nanoseconds) is after the one held: a replayed or
// reordered tally changes nothing. It reports whether it was kept.
func (s *Store) SetMessageTally(id string, t int64, raw []byte) (bool, error) {
	enc, err := s.sealBlob(raw)
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`INSERT INTO message_tallies (id, t, enc)
		SELECT id, ?, ? FROM messages WHERE id = ? AND deleted = 0
		ON CONFLICT(id) DO UPDATE SET t = excluded.t, enc = excluded.enc WHERE excluded.t > message_tallies.t`,
		t, enc, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MessageTallies returns the tally held for each of ids that has one.
func (s *Store) MessageTallies(ids []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for len(ids) > 0 {
		n := min(len(ids), 400)
		batch := ids[:n]
		ids = ids[n:]
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		rows, err := s.db.Query(`SELECT id, enc FROM message_tallies WHERE id IN (?`+
			strings.Repeat(",?", len(batch)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var enc []byte
			if err := rows.Scan(&id, &enc); err != nil {
				rows.Close()
				return nil, err
			}
			if raw, err := s.openBlob(enc); err == nil {
				out[id] = raw
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// PinnedBySender counts the live messages of a channel that sender wrote
// and that are pinned.
func (s *Store) PinnedBySender(channelID string, sender []byte) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM messages WHERE channel_id = ? AND sender = ? AND pinned = 1 AND deleted = 0`, channelID, sender).Scan(&n)
	return n, err
}

// SetPinnedLive sets a message's pinned flag outright, and reports whether
// it changed. A deleted message stays as it is.
func (s *Store) SetPinnedLive(id string, pinned bool) (bool, error) {
	v := 0
	if pinned {
		v = 1
	}
	res, err := s.db.Exec(`UPDATE messages SET pinned = ?, updated = ? WHERE id = ? AND deleted = 0 AND pinned != ?`, v, time.Now().UnixNano(), id, v)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MirrorStateRow is the state of one remote message the bridge last sent:
// its tally as sent, and whether it is pinned.
type MirrorStateRow struct {
	Guild, Net, Mid, Room string
	State                 string
	Pinned                bool
	At                    int64
}

// MirrorState returns the state last sent for a remote message.
func (s *Store) MirrorState(guild, net, mid string) (MirrorStateRow, bool, error) {
	r := MirrorStateRow{Guild: guild, Net: net, Mid: mid}
	var pinned int
	err := s.db.QueryRow(`SELECT room, state, pinned, at FROM mirror_state WHERE guild = ? AND net = ? AND mid = ?`, guild, net, mid).
		Scan(&r.Room, &r.State, &pinned, &r.At)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	r.Pinned = pinned != 0
	return r, true, nil
}

// SetMirrorState records the state sent for a remote message.
func (s *Store) SetMirrorState(r MirrorStateRow) error {
	pinned := 0
	if r.Pinned {
		pinned = 1
	}
	_, err := s.db.Exec(`INSERT INTO mirror_state (guild, net, mid, room, state, pinned, at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(guild, net, mid) DO UPDATE SET state = excluded.state, pinned = excluded.pinned, at = excluded.at`,
		r.Guild, r.Net, r.Mid, r.Room, r.State, pinned, r.At)
	return err
}

// MirrorPinnedInRoom lists the remote messages of a room last sent as
// pinned.
func (s *Store) MirrorPinnedInRoom(guild, net, room string) ([]string, error) {
	rows, err := s.db.Query(`SELECT mid FROM mirror_state WHERE guild = ? AND net = ? AND room = ? AND pinned = 1`, guild, net, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var mid string
		if err := rows.Scan(&mid); err != nil {
			return nil, err
		}
		out = append(out, mid)
	}
	return out, rows.Err()
}

// PruneMirrorState drops states written before cutoff (unix seconds) that
// are not pinned: a pin is kept, so an unpin however late is seen.
func (s *Store) PruneMirrorState(cutoff int64) error {
	_, err := s.db.Exec(`DELETE FROM mirror_state WHERE at < ? AND pinned = 0`, cutoff)
	return err
}

// OriginRow is one held message that carries an origin, as the move record
// reads it (DISCORD-BRIDGE 14.2): the row's identity, which checkOrigin binds
// the origin to, and the origin opened.
type OriginRow struct {
	ID, ChannelID string
	Sender        []byte
	Sent          int64 // unix nanoseconds
	Origin        []byte
}

// OriginRows calls fn for every live message in channelIDs that carries an
// origin, oldest first. A row whose origin does not open is left out. fn must
// not use the store: the query is open while it runs.
func (s *Store) OriginRows(channelIDs []string, fn func(OriginRow)) error {
	return s.originRows(channelIDs, "", nil, fn)
}

// OriginRowsSince is OriginRows for the chat rows (kind ”) sent at or after
// sinceNano, the rows GuildActivitySince counts.
func (s *Store) OriginRowsSince(channelIDs []string, sinceNano int64, fn func(OriginRow)) error {
	return s.originRows(channelIDs, " AND m.kind = '' AND m.sent >= ?", []any{sinceNano}, fn)
}

func (s *Store) originRows(channelIDs []string, cond string, condArgs []any, fn func(OriginRow)) error {
	for len(channelIDs) > 0 {
		n := min(len(channelIDs), 200)
		batch := channelIDs[:n]
		channelIDs = channelIDs[n:]
		args := make([]any, len(batch), len(batch)+len(condArgs))
		for i, id := range batch {
			args[i] = id
		}
		args = append(args, condArgs...)
		rows, err := s.db.Query(`SELECT m.id, m.channel_id, m.sender, m.sent, o.enc
			FROM messages m JOIN message_origins o ON o.id = m.id
			WHERE m.deleted = 0 AND m.channel_id IN (?`+strings.Repeat(",?", len(batch)-1)+`)`+cond+`
			ORDER BY m.sent, m.id`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r OriginRow
			var enc []byte
			if err := rows.Scan(&r.ID, &r.ChannelID, &r.Sender, &r.Sent, &enc); err != nil {
				rows.Close()
				return err
			}
			raw, err := s.openBlob(enc)
			if err != nil {
				continue
			}
			r.Origin = raw
			fn(r)
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	return nil
}

// PersonaRename is one rename this device saw: a persona record replaced by
// one with another name (DISCORD-BRIDGE 14.2). Local only; never sent.
type PersonaRename struct {
	Net, PID, Old, New string
	At                 int64 // unix seconds this device saw it
}

// MaxPersonaRenames bounds a guild's notes; the oldest go first.
const MaxPersonaRenames = 4096

// NotePersonaRename keeps one rename, dropping the guild's oldest beyond
// MaxPersonaRenames.
func (s *Store) NotePersonaRename(guildID string, r PersonaRename) error {
	if _, err := s.db.Exec(`INSERT INTO bridge_persona_names (guild_id, net, pid, old, new, at) VALUES (?, ?, ?, ?, ?, ?)`,
		guildID, r.Net, r.PID, r.Old, r.New, r.At); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM bridge_persona_names WHERE guild_id = ? AND rowid NOT IN
		(SELECT rowid FROM bridge_persona_names WHERE guild_id = ? ORDER BY at DESC, rowid DESC LIMIT ?)`,
		guildID, guildID, MaxPersonaRenames)
	return err
}

// PersonaRenames is the guild's renames, oldest first.
func (s *Store) PersonaRenames(guildID string) ([]PersonaRename, error) {
	rows, err := s.db.Query(`SELECT net, pid, old, new, at FROM bridge_persona_names WHERE guild_id = ? ORDER BY at, rowid`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PersonaRename
	for rows.Next() {
		var r PersonaRename
		if err := rows.Scan(&r.Net, &r.PID, &r.Old, &r.New, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
