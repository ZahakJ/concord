package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// Personal invites (docs/PERSONAL-INVITES.md 1.2).
//
//	pinvites       the owner's registry: one row per invite he minted, on
//	               the device that hosts it. Sealed under the store key
//	               whole; the invite id and the guild are the only clear
//	               columns, and rev is the row's edition, so every state
//	               change is a compare-and-swap that two processes on one
//	               profile cannot both win.
//	pinvite_joins  the joiner's side: an invite this account redeemed and
//	               what the host said it was, until the member answers the
//	               consent screen. Sealed too.
//
// The registry never holds an invite's secret; the app checks that, the
// store just keeps what it is given.

func (s *Store) migratePInvite() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS pinvites (
  iid        TEXT PRIMARY KEY,
  guild_id   TEXT NOT NULL,
  rev        INTEGER NOT NULL,
  sealed     BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS pinvites_guild ON pinvites (guild_id);
CREATE TABLE IF NOT EXISTS pinvite_joins (
  guild_id   TEXT NOT NULL,
  iid        TEXT NOT NULL,
  created    INTEGER NOT NULL,
  sealed     BLOB NOT NULL,
  PRIMARY KEY (guild_id, iid)
)`); err != nil {
		return fmt.Errorf("store: migrate pinvite: %w", err)
	}
	return nil
}

// PInviteRow is one registry row as stored: Plain is the app's JSON.
type PInviteRow struct {
	IID, GuildID string
	Rev          int64
	Plain        []byte
}

// sealBound seals plain with a label and a name in front of it, so a row
// sealed for one invite does not open as another's.
func (s *Store) sealBound(label, name string, plain []byte) ([]byte, error) {
	b := make([]byte, 0, len(label)+len(name)+2+len(plain))
	b = append(append(append(append(append(b, label...), 0), name...), 0), plain...)
	return s.sealBlob(b)
}

func (s *Store) openBound(label, name string, sealed []byte) ([]byte, error) {
	b, err := s.openBlob(sealed)
	if err != nil {
		return nil, err
	}
	pre := label + "\x00" + name + "\x00"
	if len(b) < len(pre) || string(b[:len(pre)]) != pre {
		return nil, errors.New("store: sealed row belongs to another record")
	}
	return b[len(pre):], nil
}

// AddPInvite stores a new registry row. It refuses an id already held.
func (s *Store) AddPInvite(iid, guildID string, plain []byte) (bool, error) {
	sealed, err := s.sealBound("pinvite", iid, plain)
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`INSERT INTO pinvites (iid, guild_id, rev, sealed) VALUES (?, ?, 1, ?) ON CONFLICT DO NOTHING`, iid, guildID, sealed)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// PInvite returns one row, or ok=false.
func (s *Store) PInvite(iid string) (PInviteRow, bool, error) {
	var r PInviteRow
	var sealed []byte
	err := s.db.QueryRow(`SELECT iid, guild_id, rev, sealed FROM pinvites WHERE iid = ?`, iid).Scan(&r.IID, &r.GuildID, &r.Rev, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if r.Plain, err = s.openBound("pinvite", r.IID, sealed); err != nil {
		return PInviteRow{}, false, err
	}
	return r, true, nil
}

// PInvites returns the guild's rows (every guild's when guildID is "").
// A row that does not open is left out.
func (s *Store) PInvites(guildID string) ([]PInviteRow, error) {
	q := `SELECT iid, guild_id, rev, sealed FROM pinvites WHERE guild_id = ? ORDER BY iid`
	args := []any{guildID}
	if guildID == "" {
		q, args = `SELECT iid, guild_id, rev, sealed FROM pinvites ORDER BY iid`, nil
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PInviteRow
	for rows.Next() {
		var r PInviteRow
		var sealed []byte
		if err := rows.Scan(&r.IID, &r.GuildID, &r.Rev, &sealed); err != nil {
			return nil, err
		}
		if r.Plain, err = s.openBound("pinvite", r.IID, sealed); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdatePInvite replaces a row's content if it is still at rev, and reports
// whether it was. A false means someone else changed it first: read it again.
func (s *Store) UpdatePInvite(iid string, rev int64, plain []byte) (bool, error) {
	sealed, err := s.sealBound("pinvite", iid, plain)
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`UPDATE pinvites SET sealed = ?, rev = rev + 1 WHERE iid = ? AND rev = ?`, sealed, iid, rev)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// DeletePInvite removes a row if it is still at rev.
func (s *Store) DeletePInvite(iid string, rev int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM pinvites WHERE iid = ? AND rev = ?`, iid, rev)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// PInviteRawForTest returns a row's bytes exactly as they sit in the
// database, for the test that the registry holds no invite secret.
func (s *Store) PInviteRawForTest(iid string) []byte {
	var sealed []byte
	_ = s.db.QueryRow(`SELECT sealed FROM pinvites WHERE iid = ?`, iid).Scan(&sealed)
	return sealed
}

// SavePInviteJoin keeps (or replaces) the joiner's record of a redeemed invite.
func (s *Store) SavePInviteJoin(guildID, iid string, plain []byte, created int64) error {
	sealed, err := s.sealBound("pinvite-join", guildID+"|"+iid, plain)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO pinvite_joins (guild_id, iid, created, sealed) VALUES (?, ?, ?, ?)
		ON CONFLICT(guild_id, iid) DO UPDATE SET sealed = excluded.sealed`, guildID, iid, created, sealed)
	return err
}

// DeletePInviteJoin forgets one of the joiner's records. Absent is not an
// error.
func (s *Store) DeletePInviteJoin(guildID, iid string) error {
	_, err := s.db.Exec(`DELETE FROM pinvite_joins WHERE guild_id = ? AND iid = ?`, guildID, iid)
	return err
}

// PInviteJoins returns the joiner's records, newest first, at most 64.
func (s *Store) PInviteJoins() ([]PInviteRow, error) {
	rows, err := s.db.Query(`SELECT guild_id, iid, sealed FROM pinvite_joins ORDER BY created DESC, iid LIMIT 64`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PInviteRow
	for rows.Next() {
		var r PInviteRow
		var sealed []byte
		if err := rows.Scan(&r.GuildID, &r.IID, &sealed); err != nil {
			return nil, err
		}
		if r.Plain, err = s.openBound("pinvite-join", r.GuildID+"|"+r.IID, sealed); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
