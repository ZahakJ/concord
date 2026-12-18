package transport

import (
	"crypto/sha256"
	"encoding/binary"
	"os"
	"sort"
	"sync"
)

// ID is the deduplication key for an MLS ciphertext: the same message arriving
// on a stick twice, or sent by this device and carried back, is one message.
func ID(payload []byte) [16]byte {
	sum := sha256.Sum256(payload)
	var id [16]byte
	copy(id[:], sum[:])
	return id
}

// seenSet remembers which messages this device has already taken from a link
// or sent itself, with the day each was stamped. It outlives the freshness
// window on purpose: an entry is kept until its bundle could no longer pass the
// day check (MaxAgeDays plus a day of skew, plus a day's margin), so a replay
// meets either the set or the day field, never neither. It is written to disk
// so a restart does not reopen that window, and it is bounded: past seenCap
// the oldest days go first, and a replay of one of those still has to get past
// MLS, which refuses a generation it has already consumed.
//
// Entries are added only for messages MLS accepted, or that this device
// sent: a bundle that fails anywhere before that marks nothing, so a forged
// or premature copy cannot shadow the real one.
type seenSet struct {
	mu   sync.Mutex
	path string
	ids  map[[16]byte]uint16 // id → day
	recs int                 // records in the file, live or not
}

const (
	seenCap    = 1 << 16 // about 1.2 MB on disk at most
	seenRecLen = 16 + 2
	seenKeep   = MaxAgeDays + 3
)

func newSeenSet(path string, today uint16) *seenSet {
	s := &seenSet{path: path, ids: map[[16]byte]uint16{}}
	if path == "" {
		return s
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	for len(raw) >= seenRecLen {
		var id [16]byte
		copy(id[:], raw[:16])
		day := binary.BigEndian.Uint16(raw[16:18])
		if d, ok := s.ids[id]; !ok || day > d {
			s.ids[id] = day
		}
		raw = raw[seenRecLen:]
		s.recs++
	}
	s.expire(today)
	s.shed()
	s.compact()
	return s
}

// has reports whether id was marked.
func (s *seenSet) has(id [16]byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.ids[id]
	return ok
}

// mark records id as taken on day and reports whether it was new.
func (s *seenSet) mark(id [16]byte, day, today uint16) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ids[id]; ok {
		return false
	}
	s.ids[id] = day
	if len(s.ids) > seenCap {
		s.expire(today)
		s.shed()
	}
	if s.path == "" {
		return true
	}
	if s.recs >= 2*seenCap {
		s.compact()
		return true
	}
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return true
	}
	var rec [seenRecLen]byte
	copy(rec[:16], id[:])
	binary.BigEndian.PutUint16(rec[16:], day)
	if _, err := f.Write(rec[:]); err == nil {
		s.recs++
	}
	_ = f.Close()
	return true
}

// expire drops entries whose bundles can no longer pass the day check.
func (s *seenSet) expire(today uint16) {
	for id, d := range s.ids {
		if int(today)-int(d) > seenKeep {
			delete(s.ids, id)
		}
	}
}

// shed drops the oldest entries until the set is an eighth under its cap,
// so a full set sorts once per few thousand marks, not on every one.
func (s *seenSet) shed() {
	if len(s.ids) <= seenCap {
		return
	}
	over := len(s.ids) - seenCap + seenCap/8
	type e struct {
		id  [16]byte
		day uint16
	}
	all := make([]e, 0, len(s.ids))
	for id, d := range s.ids {
		all = append(all, e{id, d})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].day < all[j].day })
	for _, x := range all[:over] {
		delete(s.ids, x.id)
	}
}

// compact rewrites the file with only the live entries.
func (s *seenSet) compact() {
	if s.path == "" {
		return
	}
	buf := make([]byte, 0, len(s.ids)*seenRecLen)
	for id, d := range s.ids {
		buf = append(buf, id[:]...)
		buf = binary.BigEndian.AppendUint16(buf, d)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o600); err != nil {
		return
	}
	if os.Rename(tmp, s.path) == nil {
		s.recs = len(s.ids)
	}
}
