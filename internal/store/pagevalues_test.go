package store

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"
)

func readFileIfAny(p string) ([]byte, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

func TestPageValuesRoundTripAndSurviveReopen(t *testing.T) {
	s, path := openTestStore(t)
	draft := "half a sentence about the meeting"
	if err := s.WritePageValues(map[string]string{"concord.draft.c1": draft, "concord.prefs": `{"theme":"light"}`}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.WritePageValues(map[string]string{"concord.outbox": "[]"}, []string{"concord.prefs"}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s2, err := Open(path, bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	m, err := s2.PageValues()
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || m["concord.draft.c1"] != draft || m["concord.outbox"] != "[]" {
		t.Fatalf("got %q", m)
	}
}

// The point of the table: the text is not in the file.
func TestPageValuesAreSealedAtRest(t *testing.T) {
	s, path := openTestStore(t)
	secret := "meet me behind the library at nine"
	if err := s.WritePageValues(map[string]string{"concord.draft.c1": secret}, nil); err != nil {
		t.Fatal(err)
	}
	var enc []byte
	if err := s.db.QueryRow(`SELECT v FROM page_values WHERE k = 'concord.draft.c1'`).Scan(&enc); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(enc, []byte("library")) {
		t.Fatal("value stored in the clear")
	}
	_ = s.Close()
	for _, suffix := range []string{"", "-wal"} {
		raw, err := readFileIfAny(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("library")) {
			t.Fatalf("plaintext found in %s", path+suffix)
		}
	}
	// Under another data key, nothing opens.
	other, err := Open(path, bytes.Repeat([]byte{0x43}, 32))
	if err == nil {
		defer other.Close()
		if m, _ := other.PageValues(); len(m) != 0 {
			t.Fatalf("opened under another key: %q", m)
		}
	}
}

// A sealed value moved to another name does not open there.
func TestPageValueBoundToItsName(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.WritePageValues(map[string]string{"concord.draft.a": "for a", "concord.draft.b": "for b"}, nil); err != nil {
		t.Fatal(err)
	}
	var enc []byte
	if err := s.db.QueryRow(`SELECT v FROM page_values WHERE k = 'concord.draft.a'`).Scan(&enc); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE page_values SET v = ? WHERE k = 'concord.draft.b'`, enc); err != nil {
		t.Fatal(err)
	}
	m, err := s.PageValues()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m["concord.draft.b"]; ok || m["concord.draft.a"] != "for a" {
		t.Fatalf("got %q", m)
	}
}

func TestPageValuesBounds(t *testing.T) {
	s, _ := openTestStore(t)
	bad := []map[string]string{
		{"": "x"},
		{strings.Repeat("k", PageValueMaxKey+1): "x"},
		{"has space": "x"},
		{"concord.big": strings.Repeat("v", PageValueMaxValue+1)},
	}
	for _, set := range bad {
		err := s.WritePageValues(set, nil)
		var pe *PageValueError
		if !errors.Is(err, ErrPageValue) || !errors.As(err, &pe) {
			t.Fatalf("%.40q: err %v", set, err)
		}
		for k := range set {
			if pe.Key != k {
				t.Fatalf("named %.40q, want %.40q", pe.Key, k)
			}
		}
	}
	// A refused batch changes nothing, the good half included, and the error
	// names the value at fault so the page can send the rest without it.
	err := s.WritePageValues(map[string]string{"ok": "1", "bad key": "2"}, nil)
	var pe *PageValueError
	if !errors.As(err, &pe) || pe.Key != "bad key" {
		t.Fatal(err)
	}
	if m, _ := s.PageValues(); len(m) != 0 {
		t.Fatalf("partial batch landed: %q", m)
	}
}

func TestPageValuesTotalBound(t *testing.T) {
	s, _ := openTestStore(t)
	v := strings.Repeat("v", PageValueMaxValue)
	var err error
	for i := 0; i < PageValuesMaxSize/PageValueMaxValue+2 && err == nil; i++ {
		err = s.WritePageValues(map[string]string{"k" + strconv.Itoa(i): v}, nil)
	}
	var pe *PageValueError
	if !errors.As(err, &pe) || pe.Key != "" {
		t.Fatalf("total bound not enforced: %v", err)
	}
}

func TestPageKeyIsStableAndNotTheDataKey(t *testing.T) {
	s, _ := openTestStore(t)
	a, err := s.PageKey()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.PageKey()
	if len(a) != 32 || !bytes.Equal(a, b) || bytes.Equal(a, s.key[:]) {
		t.Fatalf("page key %x", a)
	}
}

// TestPageValueOne: one value by name, the same as the full read gives, and a
// missing name is "none", not an error.
func TestPageValueOne(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.WritePageValues(map[string]string{"concord.notifs": `{"channels":{"c1":"none"}}`}, nil); err != nil {
		t.Fatal(err)
	}
	v, ok, err := s.PageValue("concord.notifs")
	if err != nil || !ok || v != `{"channels":{"c1":"none"}}` {
		t.Fatalf("PageValue = %q, %v, %v", v, ok, err)
	}
	if v, ok, err := s.PageValue("concord.missing"); err != nil || ok || v != "" {
		t.Fatalf("a missing value = %q, %v, %v", v, ok, err)
	}
}
