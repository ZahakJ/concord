package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// Archive links (docs/MIGRATION-DISCORD.md 2, docs/PERSONAL-INVITES.md 8.2).
//
// Four records, all kept as the exact bytes that arrived, because every one
// of them is signed and is served on to other members as it came:
//
//	link_tables     the owner's current link table, one per guild
//	link_table_seqs the highest edition seen from each signer, so an old
//	                edition cannot come back when ownership does
//	link_claims2    members' claims still in play, by guild, account key and
//	                claim id: one key can never squat another key's id
//	link_unlinks    members' withdrawals, never evicted
//	link_looks      members' choice to show their current look on their
//	                archived rows: one record per key and evidence, the
//	                highest n (on equal n, false wins)
//	link_spent2     claims that are no longer pending and must not become
//	                pending again (confirmed, declined or withdrawn), by the
//	                same key; an empty key spends the id for every key (a
//	                table naming it as evidence, which is the owner's call)
//
// The store decides nothing: every check is the app's, made before a row is
// written and again when one is read. What the store does enforce is the
// caps, inside the same statement that writes, so two arrivals cannot both
// slip under a bound.
//
// link_known keeps the account keys this device has seen hold a claim or a
// link in a guild: an unlink is stored only from an account the guild seats
// or has seated, and this is how "has seated" is remembered.
//
// The owner's author map (2.11) is local to his devices, sealed under the
// store key, and never served.

func (s *Store) migrateChronLink() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS link_tables (
  guild_id   TEXT PRIMARY KEY,
  table_id   TEXT NOT NULL,
  signer     TEXT NOT NULL,
  seq        INTEGER NOT NULL,
  raw        BLOB NOT NULL
);
DROP TABLE IF EXISTS link_claims;
DROP TABLE IF EXISTS link_spent;
CREATE TABLE IF NOT EXISTS link_table_seqs (
  guild_id   TEXT NOT NULL,
  signer     TEXT NOT NULL,
  seq        INTEGER NOT NULL,
  table_id   TEXT NOT NULL,
  PRIMARY KEY (guild_id, signer)
);
CREATE TABLE IF NOT EXISTS link_claims2 (
  guild_id   TEXT NOT NULL,
  key_fpr    TEXT NOT NULL,
  claim_id   TEXT NOT NULL,
  raw        BLOB NOT NULL,
  created    INTEGER NOT NULL,
  PRIMARY KEY (guild_id, key_fpr, claim_id)
);
CREATE TABLE IF NOT EXISTS link_unlinks (
  guild_id   TEXT NOT NULL,
  key_fpr    TEXT NOT NULL,
  kind       TEXT NOT NULL,
  evidence   TEXT NOT NULL,
  raw        BLOB NOT NULL,
  PRIMARY KEY (guild_id, key_fpr, kind, evidence)
);
CREATE TABLE IF NOT EXISTS link_spent2 (
  guild_id   TEXT NOT NULL,
  key_fpr    TEXT NOT NULL,
  claim_id   TEXT NOT NULL,
  why        TEXT NOT NULL,
  PRIMARY KEY (guild_id, key_fpr, claim_id)
);
CREATE TABLE IF NOT EXISTS link_known (
  guild_id   TEXT NOT NULL,
  key_fpr    TEXT NOT NULL,
  PRIMARY KEY (guild_id, key_fpr)
);
CREATE TABLE IF NOT EXISTS link_own_claims (
  guild_id   TEXT NOT NULL,
  claim_id   TEXT NOT NULL,
  raw        BLOB NOT NULL,
  created    INTEGER NOT NULL,
  PRIMARY KEY (guild_id, claim_id)
);
CREATE TABLE IF NOT EXISTS link_looks (
  guild_id   TEXT NOT NULL,
  key_fpr    TEXT NOT NULL,
  kind       TEXT NOT NULL,
  evidence   TEXT NOT NULL,
  n          INTEGER NOT NULL,
  look       INTEGER NOT NULL,
  raw        BLOB NOT NULL,
  PRIMARY KEY (guild_id, key_fpr, kind, evidence)
);
CREATE TABLE IF NOT EXISTS link_author_maps (
  guild_id   TEXT PRIMARY KEY,
  sealed     BLOB NOT NULL
)`); err != nil {
		return fmt.Errorf("store: migrate chronlink: %w", err)
	}
	return s.migrateChronLinkIDs()
}

// LinkTableRow is a guild's stored link table.
type LinkTableRow struct {
	GuildID, TableID, Signer string
	Seq                      uint64
	Raw                      []byte
}

// LinkTable returns the guild's stored table, or ok=false.
func (s *Store) LinkTable(guildID string) (LinkTableRow, bool, error) {
	var r LinkTableRow
	var seq int64
	err := s.rd().QueryRow(`SELECT guild_id, table_id, signer, seq, raw FROM link_tables WHERE guild_id = ?`, guildID).
		Scan(&r.GuildID, &r.TableID, &r.Signer, &seq, &r.Raw)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("store: link table: %w", err)
	}
	r.Seq = uint64(seq)
	return r, true, nil
}

// ReplaceLinkTable stores r as the guild's table if, inside one statement,
// the row it replaces is still prev (by table id, "" meaning none). The app
// decides which edition wins; this only stops two concurrent winners.
func (s *Store) ReplaceLinkTable(r LinkTableRow, prevID string) (bool, error) {
	var res sql.Result
	var err error
	if prevID == "" {
		res, err = s.db.Exec(`INSERT INTO link_tables (guild_id, table_id, signer, seq, raw) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(guild_id) DO NOTHING`, r.GuildID, r.TableID, r.Signer, int64(r.Seq), r.Raw)
	} else {
		res, err = s.db.Exec(`UPDATE link_tables SET table_id = ?, signer = ?, seq = ?, raw = ? WHERE guild_id = ? AND table_id = ?`,
			r.TableID, r.Signer, int64(r.Seq), r.Raw, r.GuildID, prevID)
	}
	if err != nil {
		return false, fmt.Errorf("store: save link table: %w", err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, nil
}

// LinkTableSeq is the highest edition this device has accepted from signer
// in the guild (its seq and table id), or ok=false.
func (s *Store) LinkTableSeq(guildID, signer string) (seq uint64, tableID string, ok bool) {
	var n int64
	err := s.rd().QueryRow(`SELECT seq, table_id FROM link_table_seqs WHERE guild_id = ? AND signer = ?`, guildID, signer).Scan(&n, &tableID)
	if err != nil {
		return 0, "", false
	}
	return uint64(n), tableID, true
}

// NoteLinkTableSeq raises signer's high-water mark to (seq, tableID) if that
// edition beats the one recorded: a higher seq, or on an equal seq the
// smaller table id, the same order ingest uses.
func (s *Store) NoteLinkTableSeq(guildID, signer string, seq uint64, tableID string) error {
	_, err := s.db.Exec(`INSERT INTO link_table_seqs (guild_id, signer, seq, table_id) VALUES (?, ?, ?, ?)
		ON CONFLICT(guild_id, signer) DO UPDATE SET seq = excluded.seq, table_id = excluded.table_id
		WHERE excluded.seq > link_table_seqs.seq OR (excluded.seq = link_table_seqs.seq AND excluded.table_id < link_table_seqs.table_id)`,
		guildID, signer, int64(seq), tableID)
	return err
}

// LinkClaimRow is one stored claim.
type LinkClaimRow struct {
	ClaimID, GuildID, KeyFpr string
	Raw                      []byte
	Created                  int64
}

// LinkClaims returns the guild's stored claims, oldest first.
func (s *Store) LinkClaims(guildID string) ([]LinkClaimRow, error) {
	rows, err := s.rd().Query(`SELECT claim_id, guild_id, key_fpr, raw, created FROM link_claims2 WHERE guild_id = ? ORDER BY created, key_fpr, claim_id`, guildID)
	if err != nil {
		return nil, fmt.Errorf("store: link claims: %w", err)
	}
	defer rows.Close()
	var out []LinkClaimRow
	for rows.Next() {
		var r LinkClaimRow
		if err := rows.Scan(&r.ClaimID, &r.GuildID, &r.KeyFpr, &r.Raw, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LinkClaim returns one stored claim by guild, account key and id.
func (s *Store) LinkClaim(guildID, keyFpr, claimID string) (LinkClaimRow, bool, error) {
	var r LinkClaimRow
	err := s.rd().QueryRow(`SELECT claim_id, guild_id, key_fpr, raw, created FROM link_claims2 WHERE guild_id = ? AND key_fpr = ? AND claim_id = ?`,
		guildID, keyFpr, claimID).
		Scan(&r.ClaimID, &r.GuildID, &r.KeyFpr, &r.Raw, &r.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("store: link claim: %w", err)
	}
	return r, true, nil
}

// ErrLinkCap is a claim or an unlink refused for a cap.
var ErrLinkCap = errors.New("store: link record cap reached")

// SaveLinkClaim stores a claim, unless that key already holds it, it is spent
// for that key (or for every key), or the account already has perAccount
// claims or the guild perGuild. Reports whether a new row was written. The
// caps are checked in the INSERT itself.
func (s *Store) SaveLinkClaim(r LinkClaimRow, perAccount, perGuild int) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO link_claims2 (guild_id, key_fpr, claim_id, raw, created)
		SELECT ?, ?, ?, ?, ?
		WHERE (SELECT COUNT(*) FROM link_claims2 WHERE guild_id = ? AND key_fpr = ?) < ?
		  AND (SELECT COUNT(*) FROM link_claims2 WHERE guild_id = ?) < ?
		  AND NOT EXISTS (SELECT 1 FROM link_spent2 WHERE guild_id = ? AND claim_id = ? AND key_fpr IN (?, ''))
		ON CONFLICT DO NOTHING`,
		r.GuildID, r.KeyFpr, r.ClaimID, r.Raw, r.Created,
		r.GuildID, r.KeyFpr, perAccount,
		r.GuildID, perGuild,
		r.GuildID, r.ClaimID, r.KeyFpr)
	if err != nil {
		return false, fmt.Errorf("store: save link claim: %w", err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, nil
}

// CountLinkClaims counts the claims an account holds in a guild, and the
// guild's total.
func (s *Store) CountLinkClaims(guildID, keyFpr string) (mine, all int, err error) {
	err = s.rd().QueryRow(`SELECT
		(SELECT COUNT(*) FROM link_claims2 WHERE guild_id = ? AND key_fpr = ?),
		(SELECT COUNT(*) FROM link_claims2 WHERE guild_id = ?)`, guildID, keyFpr, guildID).Scan(&mine, &all)
	return
}

// SpendLinkClaim marks a claim as no longer pending, for good, and drops its
// row: why is "linked", "declined", "withdrawn" or "gone". keyFpr is the
// account whose claim it is; "" spends the id for every key and drops every
// row holding it.
func (s *Store) SpendLinkClaim(guildID, keyFpr, claimID, why string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO link_spent2 (guild_id, key_fpr, claim_id, why) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		guildID, keyFpr, claimID, why); err != nil {
		return fmt.Errorf("store: spend link claim: %w", err)
	}
	if keyFpr == "" {
		_, err = tx.Exec(`DELETE FROM link_claims2 WHERE guild_id = ? AND claim_id = ?`, guildID, claimID)
	} else {
		_, err = tx.Exec(`DELETE FROM link_claims2 WHERE guild_id = ? AND key_fpr = ? AND claim_id = ?`, guildID, keyFpr, claimID)
	}
	if err != nil {
		return fmt.Errorf("store: spend link claim: %w", err)
	}
	return tx.Commit()
}

// DropLinkClaim removes a claim's row without spending it: its account left
// the guild, and the claim may be served again if they come back.
func (s *Store) DropLinkClaim(guildID, keyFpr, claimID string) error {
	_, err := s.db.Exec(`DELETE FROM link_claims2 WHERE guild_id = ? AND key_fpr = ? AND claim_id = ?`, guildID, keyFpr, claimID)
	return err
}

// LinkSpent reports why keyFpr's claim id was spent, or "". A spend for
// every key counts; the key's own mark wins when both exist.
func (s *Store) LinkSpent(guildID, keyFpr, claimID string) string {
	var why string
	_ = s.rd().QueryRow(`SELECT why FROM link_spent2 WHERE guild_id = ? AND claim_id = ? AND key_fpr IN (?, '')
		ORDER BY key_fpr DESC LIMIT 1`, guildID, claimID, keyFpr).Scan(&why)
	return why
}

// LinkUnlinkRow is one stored unlink.
type LinkUnlinkRow struct {
	GuildID, KeyFpr, Kind, Evidence string
	Raw                             []byte
}

// SaveLinkUnlink stores an unlink unless the account already has perAccount
// or the guild perGuild. Never evicted. Reports whether a new row was written.
// An exempt unlink (one naming something the guild holds under that key: the
// app decides) is stored whatever the caps say; its count is bounded by what
// it names.
func (s *Store) SaveLinkUnlink(r LinkUnlinkRow, perAccount, perGuild int) (bool, error) {
	return s.saveLinkUnlink(r, perAccount, perGuild, false)
}

// SaveLinkUnlinkExempt is SaveLinkUnlink for an unlink outside the caps.
func (s *Store) SaveLinkUnlinkExempt(r LinkUnlinkRow) (bool, error) {
	return s.saveLinkUnlink(r, 0, 0, true)
}

func (s *Store) saveLinkUnlink(r LinkUnlinkRow, perAccount, perGuild int, exempt bool) (bool, error) {
	var res sql.Result
	var err error
	if exempt {
		res, err = s.db.Exec(`INSERT INTO link_unlinks (guild_id, key_fpr, kind, evidence, raw) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT DO NOTHING`, r.GuildID, r.KeyFpr, r.Kind, r.Evidence, r.Raw)
	} else {
		res, err = s.db.Exec(`INSERT INTO link_unlinks (guild_id, key_fpr, kind, evidence, raw)
		SELECT ?, ?, ?, ?, ?
		WHERE (SELECT COUNT(*) FROM link_unlinks WHERE guild_id = ? AND key_fpr = ?) < ?
		  AND (SELECT COUNT(*) FROM link_unlinks WHERE guild_id = ?) < ?
		ON CONFLICT DO NOTHING`,
			r.GuildID, r.KeyFpr, r.Kind, r.Evidence, r.Raw,
			r.GuildID, r.KeyFpr, perAccount,
			r.GuildID, perGuild)
	}
	if err != nil {
		return false, fmt.Errorf("store: save link unlink: %w", err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, nil
}

// SeedLinkUnlinksForTest stores unlinks in one transaction, past the caps.
// Tests only: filling a guild's table one capped insert at a time is 16k
// commits, minutes under the race detector.
func (s *Store) SeedLinkUnlinksForTest(rows []LinkUnlinkRow) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`INSERT INTO link_unlinks (guild_id, key_fpr, kind, evidence, raw) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, r := range rows {
		if _, err := st.Exec(r.GuildID, r.KeyFpr, r.Kind, r.Evidence, r.Raw); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LinkUnlinks returns a guild's unlinks.
func (s *Store) LinkUnlinks(guildID string) ([]LinkUnlinkRow, error) {
	rows, err := s.rd().Query(`SELECT guild_id, key_fpr, kind, evidence, raw FROM link_unlinks WHERE guild_id = ? ORDER BY key_fpr, kind, evidence`, guildID)
	if err != nil {
		return nil, fmt.Errorf("store: link unlinks: %w", err)
	}
	defer rows.Close()
	var out []LinkUnlinkRow
	for rows.Next() {
		var r LinkUnlinkRow
		if err := rows.Scan(&r.GuildID, &r.KeyFpr, &r.Kind, &r.Evidence, &r.Raw); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CountLinkUnlinks counts an account's unlinks in a guild.
func (s *Store) CountLinkUnlinks(guildID, keyFpr string) int {
	var n int
	_ = s.rd().QueryRow(`SELECT COUNT(*) FROM link_unlinks WHERE guild_id = ? AND key_fpr = ?`, guildID, keyFpr).Scan(&n)
	return n
}

// HasLinkUnlink reports whether an unlink by keyFpr names this evidence.
func (s *Store) HasLinkUnlink(guildID, keyFpr, kind, evidence string) bool {
	var n int
	_ = s.rd().QueryRow(`SELECT COUNT(*) FROM link_unlinks WHERE guild_id = ? AND key_fpr = ? AND kind = ? AND evidence = ?`,
		guildID, keyFpr, kind, evidence).Scan(&n)
	return n > 0
}

// NoteLinkKey remembers that an account held a claim or a link in a guild.
func (s *Store) NoteLinkKey(guildID, keyFpr string) error {
	_, err := s.db.Exec(`INSERT INTO link_known (guild_id, key_fpr) VALUES (?, ?) ON CONFLICT DO NOTHING`, guildID, keyFpr)
	return err
}

// LinkKeyKnown reports whether NoteLinkKey was ever called for the pair.
func (s *Store) LinkKeyKnown(guildID, keyFpr string) bool {
	var n int
	_ = s.rd().QueryRow(`SELECT COUNT(*) FROM link_known WHERE guild_id = ? AND key_fpr = ?`, guildID, keyFpr).Scan(&n)
	return n > 0
}

// SaveLinkAuthorMap seals and stores the owner's author map for a guild.
func (s *Store) SaveLinkAuthorMap(guildID string, plain []byte) error {
	b := make([]byte, 0, len(guildID)+1+len(plain))
	b = append(append(append(b, guildID...), 0), plain...)
	sealed, err := s.sealBlob(b)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO link_author_maps (guild_id, sealed) VALUES (?, ?)
		ON CONFLICT(guild_id) DO UPDATE SET sealed = excluded.sealed`, guildID, sealed)
	return err
}

// LinkAuthorMap opens the guild's author map, or ok=false. A map sealed for
// another guild's row does not open.
func (s *Store) LinkAuthorMap(guildID string) ([]byte, bool, error) {
	var sealed []byte
	err := s.rd().QueryRow(`SELECT sealed FROM link_author_maps WHERE guild_id = ?`, guildID).Scan(&sealed)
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
	if len(b) < len(guildID)+1 || string(b[:len(guildID)]) != guildID || b[len(guildID)] != 0 {
		return nil, false, errors.New("store: author map sealed for another guild")
	}
	return b[len(guildID)+1:], true, nil
}

// KeepOwnLinkClaim remembers a claim this account made, so its card can say
// what became of it after it has left every pending set.
func (s *Store) KeepOwnLinkClaim(guildID, claimID string, raw []byte, created int64) error {
	_, err := s.db.Exec(`INSERT INTO link_own_claims (guild_id, claim_id, raw, created) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		guildID, claimID, raw, created)
	return err
}

// OwnLinkClaims returns the claims this account made in a guild, newest
// first, at most 64.
func (s *Store) OwnLinkClaims(guildID string) ([][]byte, error) {
	rows, err := s.rd().Query(`SELECT raw FROM link_own_claims WHERE guild_id = ? ORDER BY created DESC, claim_id LIMIT 64`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// LinkLookRow is a member's look record, one per key and evidence.
type LinkLookRow struct {
	GuildID, KeyFpr, Kind, Evidence string
	N                               uint64
	Look                            bool
	Raw                             []byte
}

// SaveLinkLook keeps r if it beats the record held for its key and evidence:
// a higher n, or the same n saying false where the held one says true. A
// record for a new key and evidence is taken only while the account holds
// fewer than perAccount and the guild fewer than perGuild. Reports whether
// anything was written.
func (s *Store) SaveLinkLook(r LinkLookRow, perAccount, perGuild int) (bool, error) {
	look := 0
	if r.Look {
		look = 1
	}
	res, err := s.db.Exec(`INSERT INTO link_looks (guild_id, key_fpr, kind, evidence, n, look, raw)
		SELECT ?, ?, ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM link_looks WHERE guild_id = ? AND key_fpr = ? AND kind = ? AND evidence = ?)
		   OR ((SELECT COUNT(*) FROM link_looks WHERE guild_id = ? AND key_fpr = ?) < ?
		  AND (SELECT COUNT(*) FROM link_looks WHERE guild_id = ?) < ?)
		ON CONFLICT (guild_id, key_fpr, kind, evidence) DO UPDATE SET n = excluded.n, look = excluded.look, raw = excluded.raw
		WHERE excluded.n > link_looks.n OR (excluded.n = link_looks.n AND excluded.look = 0 AND link_looks.look = 1)`,
		r.GuildID, r.KeyFpr, r.Kind, r.Evidence, int64(r.N), look, r.Raw,
		r.GuildID, r.KeyFpr, r.Kind, r.Evidence,
		r.GuildID, r.KeyFpr, perAccount,
		r.GuildID, perGuild)
	if err != nil {
		return false, fmt.Errorf("store: save link look: %w", err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, nil
}

// LinkLooks returns a guild's look records.
func (s *Store) LinkLooks(guildID string) ([]LinkLookRow, error) {
	rows, err := s.rd().Query(`SELECT guild_id, key_fpr, kind, evidence, n, look, raw FROM link_looks WHERE guild_id = ? ORDER BY key_fpr, kind, evidence`, guildID)
	if err != nil {
		return nil, fmt.Errorf("store: link looks: %w", err)
	}
	defer rows.Close()
	var out []LinkLookRow
	for rows.Next() {
		var r LinkLookRow
		var n int64
		var look int
		if err := rows.Scan(&r.GuildID, &r.KeyFpr, &r.Kind, &r.Evidence, &n, &look, &r.Raw); err != nil {
			return nil, err
		}
		r.N, r.Look = uint64(n), look == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// LinkLook returns the record held for one key and evidence.
func (s *Store) LinkLook(guildID, keyFpr, kind, evidence string) (LinkLookRow, bool) {
	r := LinkLookRow{GuildID: guildID, KeyFpr: keyFpr, Kind: kind, Evidence: evidence}
	var n int64
	var look int
	err := s.rd().QueryRow(`SELECT n, look, raw FROM link_looks WHERE guild_id = ? AND key_fpr = ? AND kind = ? AND evidence = ?`,
		guildID, keyFpr, kind, evidence).Scan(&n, &look, &r.Raw)
	if err != nil {
		return LinkLookRow{}, false
	}
	r.N, r.Look = uint64(n), look == 1
	return r, true
}

// DropLinkLook forgets the record for one key and evidence (the evidence was
// withdrawn by that key, so it can never be drawn again).
func (s *Store) DropLinkLook(guildID, keyFpr, kind, evidence string) error {
	_, err := s.db.Exec(`DELETE FROM link_looks WHERE guild_id = ? AND key_fpr = ? AND kind = ? AND evidence = ?`, guildID, keyFpr, kind, evidence)
	return err
}
