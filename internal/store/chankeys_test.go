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
