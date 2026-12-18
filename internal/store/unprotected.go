package store

import "fmt"

// unprotected_messages lists the rows that arrived in the clear, live, in a
// channel the guild's bot rule seals (domain.Message.Unprotected,
// docs/BOT-ACCESS.md §3.6). A table of its own rather than a column, so the
// message rows keep the layout the secure-delete scrub is measured against.
func (s *Store) migrateUnprotected() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS unprotected_messages (
  message_id TEXT PRIMARY KEY,
  channel_id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_unprotected_channel ON unprotected_messages(channel_id)`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return nil
}

// UnprotectedCount is how many rows of the channel this device holds that
// arrived unsealed where the bot rule sealed (the audit view's count).
func (s *Store) UnprotectedCount(channelID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM unprotected_messages u JOIN messages m ON m.id = u.message_id
		WHERE u.channel_id = ? AND m.deleted = 0`, channelID).Scan(&n)
	return n, err
}

// PostCounts is how many ordinary messages (no join notices or other system
// rows) each channel of channelIDs holds from
// sender (an account key), deleted ones left out: what the suggested bot
// record reads to keep a bot where it already posts.
func (s *Store) PostCounts(sender []byte, channelIDs []string) (map[string]int, error) {
	out := map[string]int{}
	for _, ch := range channelIDs {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE channel_id = ? AND sender = ? AND deleted = 0 AND kind = ''`, ch, sender).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out[ch] = n
		}
	}
	return out, nil
}
