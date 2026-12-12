package store

import (
	"fmt"
)

// Channel keys and grants (internal/app/chankeys.go, internal/chanseal).
//
// channel_keys holds the keys this account can open, sealed at rest under the
// store's body key like message bodies. channel_grants holds every verified
// grant this node has seen for a channel, kept so it can be served to a member
// who missed it; a grant is public within the guild (only its wraps are
// secret), so it is stored as received.
//
// Keys are never needed to read history (rows are stored decrypted), so a key
// superseded for long enough is deleted (DeleteChannelKeysSupersededBefore).
// Everything for a channel goes when the account is excluded from it, or the
// channel or guild is deleted (DeleteChannelSecrets).

func (s *Store) migrateChannelKeys() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS channel_keys (
  channel_id  TEXT NOT NULL,
  key_id      BLOB NOT NULL,
  guild_id    TEXT NOT NULL,
  key_enc     BLOB NOT NULL,
  seen_at     INTEGER NOT NULL,
  superseded  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (channel_id, key_id)
);
CREATE TABLE IF NOT EXISTS channel_grants (
  channel_id  TEXT NOT NULL,
  key_id      BLOB NOT NULL,
  guild_id    TEXT NOT NULL,
  grant_json  BLOB NOT NULL,
  seen_at     INTEGER NOT NULL,
  PRIMARY KEY (channel_id, key_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_grants_guild ON channel_grants(guild_id);
CREATE TABLE IF NOT EXISTS channel_taint (
  channel_id  TEXT NOT NULL,
  key_id      BLOB NOT NULL,
  guild_id    TEXT NOT NULL,
  PRIMARY KEY (channel_id, key_id)
)`); err != nil {
		return fmt.Errorf("store: migrate channel keys: %w", err)
	}
	return nil
}

// ChannelKeyRow is one stored channel key.
type ChannelKeyRow struct {
	GuildID    string
	ChannelID  string
	KeyID      []byte
	Key        []byte
	SeenAt     int64 // unix seconds this device first held it
	Superseded int64 // unix seconds it stopped being used to send; 0 = not
}

// SaveChannelKey stores a key. A key already held keeps its first-seen time.
func (s *Store) SaveChannelKey(guildID, channelID string, keyID, key []byte, seenAt int64) error {
	enc, err := s.sealBlob(key)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT OR IGNORE INTO channel_keys (channel_id, key_id, guild_id, key_enc, seen_at) VALUES (?, ?, ?, ?, ?)`,
		channelID, keyID, guildID, enc, seenAt)
	return err
}

// ChannelKeys returns every stored key, all channels.
func (s *Store) ChannelKeys() ([]ChannelKeyRow, error) {
	rows, err := s.db.Query(`SELECT guild_id, channel_id, key_id, key_enc, seen_at, superseded FROM channel_keys`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChannelKeyRow
	for rows.Next() {
		var r ChannelKeyRow
		var enc []byte
		if err := rows.Scan(&r.GuildID, &r.ChannelID, &r.KeyID, &enc, &r.SeenAt, &r.Superseded); err != nil {
			return nil, err
		}
		if r.Key, err = s.openBlob(enc); err != nil {
			continue // a row this store cannot open is no key
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SupersedeChannelKey records when a key stopped being used to send.
func (s *Store) SupersedeChannelKey(channelID string, keyID []byte, at int64) error {
	_, err := s.db.Exec(`UPDATE channel_keys SET superseded = ? WHERE channel_id = ? AND key_id = ? AND superseded = 0`, at, channelID, keyID)
	return err
}

// DeleteChannelKeysSupersededBefore deletes keys superseded before cutoff, and
// their grants.
func (s *Store) DeleteChannelKeysSupersededBefore(cutoff int64) (int64, error) {
	if _, err := s.db.Exec(`DELETE FROM channel_grants WHERE (channel_id, key_id) IN
		(SELECT channel_id, key_id FROM channel_keys WHERE superseded != 0 AND superseded < ?)`, cutoff); err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`DELETE FROM channel_keys WHERE superseded != 0 AND superseded < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SaveChannelGrant stores a verified grant as received.
func (s *Store) SaveChannelGrant(guildID, channelID string, keyID, raw []byte, seenAt int64) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO channel_grants (channel_id, key_id, guild_id, grant_json, seen_at) VALUES (?, ?, ?, ?, ?)`,
		channelID, keyID, guildID, raw, seenAt)
	return err
}

// ChannelGrantRow is one stored grant.
type ChannelGrantRow struct {
	GuildID, ChannelID string
	KeyID, Raw         []byte
	SeenAt             int64
}

// ChannelGrants returns every stored grant, all channels.
func (s *Store) ChannelGrants() ([]ChannelGrantRow, error) {
	rows, err := s.db.Query(`SELECT guild_id, channel_id, key_id, grant_json, seen_at FROM channel_grants`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChannelGrantRow
	for rows.Next() {
		var r ChannelGrantRow
		if err := rows.Scan(&r.GuildID, &r.ChannelID, &r.KeyID, &r.Raw, &r.SeenAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteChannelGrant drops one grant (superseded and no longer worth serving).
func (s *Store) DeleteChannelGrant(channelID string, keyID []byte) error {
	_, err := s.db.Exec(`DELETE FROM channel_grants WHERE channel_id = ? AND key_id = ?`, channelID, keyID)
	return err
}

// DeleteChannelKey drops one key (its grant was evicted).
func (s *Store) DeleteChannelKey(channelID string, keyID []byte) error {
	_, err := s.db.Exec(`DELETE FROM channel_keys WHERE channel_id = ? AND key_id = ?`, channelID, keyID)
	return err
}

// TaintChannelKey records that an allowed recipient could not open its wrap
// of this key: never sent under again, across restarts.
func (s *Store) TaintChannelKey(guildID, channelID string, keyID []byte) error {
	_, err := s.db.Exec(`INSERT INTO channel_taint (channel_id, key_id, guild_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, channelID, keyID, guildID)
	return err
}

// ChannelTaints lists the tainted keys, channel -> key ids.
func (s *Store) ChannelTaints() (map[string][][]byte, error) {
	rows, err := s.rd().Query(`SELECT channel_id, key_id FROM channel_taint`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][][]byte{}
	for rows.Next() {
		var ch string
		var id []byte
		if err := rows.Scan(&ch, &id); err != nil {
			return nil, err
		}
		out[ch] = append(out[ch], id)
	}
	return out, rows.Err()
}

// DeleteChannelSecrets drops every key and grant of a channel.
func (s *Store) DeleteChannelSecrets(channelID string) error {
	if _, err := s.db.Exec(`DELETE FROM channel_keys WHERE channel_id = ?`, channelID); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM channel_taint WHERE channel_id = ?`, channelID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM channel_grants WHERE channel_id = ?`, channelID)
	return err
}

// DeleteGuildChannelSecrets drops every key and grant of a guild.
func (s *Store) DeleteGuildChannelSecrets(guildID string) error {
	if _, err := s.db.Exec(`DELETE FROM channel_keys WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM channel_taint WHERE guild_id = ?`, guildID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM channel_grants WHERE guild_id = ?`, guildID)
	return err
}
