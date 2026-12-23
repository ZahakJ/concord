package store

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func pageTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "concord.db")
	key := make([]byte, 32)
	rand.Read(key)
	s, err := Open(p, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, p
}

// onDisk is the database file and its write-ahead log, as a seizer reads
// them.
func onDisk(t *testing.T, p string) []byte {
	t.Helper()
	var all []byte
	for _, f := range []string{p, p + "-wal"} {
		b, err := os.ReadFile(f)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	return all
}

// TestPageRowsSealedAndErased (slice 4: the sealed table and erasure that
// leaves the file, §11.2). Rows round-trip, a body holds nothing readable,
// and a deleted row's and a dropped picture's sealed bytes are gone from
// the file and its log once PageScrub has run.
func TestPageRowsSealedAndErased(t *testing.T) {
	s, p := pageTestStore(t)
	text := []byte("a post that must leave the disk, zebra-unicorn")
	if err := s.PageWrite([]PageOp{{Kind: "post", ID: "p1", Body: text}, {Kind: "post", ID: "p2", Body: []byte("kept")}}); err != nil {
		t.Fatal(err)
	}
	blob := make([]byte, 64<<10)
	rand.Read(blob)
	if err := s.PageBlobPut("b1", blob); err != nil {
		t.Fatal(err)
	}
	rows, err := s.PageRows()
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows %v %v", rows, err)
	}
	if got, ok, err := s.PageBlobGet("b1"); err != nil || !ok || !bytes.Equal(got, blob) {
		t.Fatal("blob", err)
	}
	s.PageScrub()
	disk := onDisk(t, p)
	if bytes.Contains(disk, []byte("zebra-unicorn")) || bytes.Contains(disk, blob[:64]) {
		t.Fatal("plaintext on disk")
	}
	var sealedRow, sealedBlob []byte
	if err := s.db.QueryRow(`SELECT body FROM pages WHERE ref = ?`, s.pageRef("post", "p1")).Scan(&sealedRow); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT body FROM page_blobs WHERE ref = ?`, s.pageRef("blob", "b1")).Scan(&sealedBlob); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(disk, sealedRow[:48]) || !bytes.Contains(disk, sealedBlob[1000:1064]) {
		t.Fatal("the probe does not find the sealed bytes it looks for")
	}

	if err := s.PageWrite([]PageOp{{Kind: "post", ID: "p1", Delete: true}}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PageBlobsKeep(nil); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if !s.PageScrub() {
		t.Fatal("scrub did not finish")
	}
	disk = onDisk(t, p)
	if bytes.Contains(disk, sealedRow[:48]) {
		t.Fatal("an erased row's sealed bytes are still in the file")
	}
	if bytes.Contains(disk, sealedBlob[1000:1064]) {
		t.Fatal("an erased picture's sealed bytes are still in the file")
	}
	rows, _ = s.PageRows()
	if len(rows) != 1 || rows[0].ID != "p2" {
		t.Fatalf("rows %v", rows)
	}
}

// TestPageRowRefChecked: a row moved under another row's ref is refused.
func TestPageRowRefChecked(t *testing.T) {
	s, _ := pageTestStore(t)
	if err := s.PageWrite([]PageOp{{Kind: "a", ID: "1", Body: []byte("x")}, {Kind: "a", ID: "2", Body: []byte("y")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE pages SET nonce = (SELECT nonce FROM pages WHERE ref = ?), body = (SELECT body FROM pages WHERE ref = ?) WHERE ref = ?`,
		s.pageRef("a", "1"), s.pageRef("a", "1"), s.pageRef("a", "2")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PageRows(); err == nil {
		t.Fatal("a row under another's ref was taken")
	}
}
