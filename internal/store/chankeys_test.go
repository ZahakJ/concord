package store

import (
	"bytes"
	"testing"
)

func TestChannelKeysRoundTripAndRetire(t *testing.T) {
	s, _ := openTestStore(t)
	key := bytes.Repeat([]byte{7}, 32)
	if err := s.SaveChannelKey("g", "c", []byte("id1"), key, 100); err != nil {
		t.Fatal(err)
	}
	// A second save keeps the first-seen time.
	_ = s.SaveChannelKey("g", "c", []byte("id1"), key, 999)
	_ = s.SaveChannelGrant("g", "c", []byte("id1"), []byte(`{"v":1}`), 100)
	rows, err := s.ChannelKeys()
	if err != nil || len(rows) != 1 || !bytes.Equal(rows[0].Key, key) || rows[0].SeenAt != 100 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	// Sealed at rest: the raw column is not the key.
	var enc []byte
	_ = s.db.QueryRow(`SELECT key_enc FROM channel_keys`).Scan(&enc)
	if bytes.Contains(enc, key) {
		t.Fatal("channel key stored in the clear")
	}
	_ = s.SupersedeChannelKey("c", []byte("id1"), 200)
	if n, _ := s.DeleteChannelKeysSupersededBefore(150); n != 0 {
		t.Fatal("deleted a key superseded after the cutoff")
	}
	if n, _ := s.DeleteChannelKeysSupersededBefore(250); n != 1 {
		t.Fatal("did not delete the superseded key")
	}
	if g, _ := s.ChannelGrants(); len(g) != 0 {
		t.Fatal("grant of a retired key kept")
	}
	_ = s.SaveChannelKey("g", "c2", []byte("id2"), key, 1)
	_ = s.SaveChannelGrant("g", "c2", []byte("id2"), []byte(`{}`), 1)
	if err := s.DeleteChannelSecrets("c2"); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.ChannelKeys(); len(k) != 0 {
		t.Fatal("channel secrets survived DeleteChannelSecrets")
	}
}

// Review C7: purging a channel (exclusion, delete) leaves nothing of it: its
// media index, saved and scheduled messages, blob refs, and the attachments
// no other channel names. An attachment another channel also names stays.
func TestPurgeChannelClearsMedia(t *testing.T) {
	s, _ := openTestStore(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, m := range [][2]string{{"m1", "secret"}, {"m2", "secret"}, {"m3", "open"}} {
		exec(`INSERT INTO messages (id, channel_id, sender, content_enc, nonce, sent) VALUES (?, ?, x'00', x'00', x'00', 1)`, m[0], m[1])
	}
	exec(`INSERT INTO attachments (blob_id, ct, size, created, last_used) VALUES ('only', x'00', 1, 1, 1), ('shared', x'00', 1, 1, 1)`)
	exec(`INSERT INTO blob_refs (blob_id, message_id) VALUES ('only', 'm1'), ('shared', 'm2'), ('shared', 'm3')`)
	exec(`INSERT INTO media_index (message_id, ord, channel_id, tab, kind, sent) VALUES ('m1', 0, 'secret', 0, 0, 1)`)
	exec(`INSERT INTO saved_messages (message_id, channel_id, at) VALUES ('m1', 'secret', 1)`)
	exec(`INSERT INTO scheduled_sends (id, channel_id, content_enc, nonce, fire_at, created) VALUES ('s1', 'secret', x'00', x'00', 1, 1)`)
	if err := s.PurgeChannel("secret"); err != nil {
		t.Fatal(err)
	}
	count := func(q string) int {
		var n int
		if err := s.db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM messages WHERE channel_id = 'secret'`:      0,
		`SELECT count(*) FROM media_index`:                               0,
		`SELECT count(*) FROM saved_messages`:                            0,
		`SELECT count(*) FROM scheduled_sends`:                           0,
		`SELECT count(*) FROM blob_refs WHERE message_id IN ('m1','m2')`: 0,
		`SELECT count(*) FROM attachments WHERE blob_id = 'only'`:        0,
		`SELECT count(*) FROM attachments WHERE blob_id = 'shared'`:      1,
		`SELECT count(*) FROM messages WHERE channel_id = 'open'`:        1,
	} {
		if got := count(q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
}
