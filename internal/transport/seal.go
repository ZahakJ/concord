package transport

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"
)

// The wire format. A sealed bundle:
//
//	[0]      0xC3             sealed bundle, format 2
//	[1:3]    day              days since 1970-01-01 UTC, big-endian
//	[3:11]   tag              HMAC-SHA256(tagKey, day)[:8]
//	[11:23]  nonce            random
//	[23:]    AES-256-GCM(sealKey, nonce, inner, associated data = [0:23])
//
//	inner:   [0] kind (1 channel message, 2 commit)
//	         [1:9] topic reference, SHA-256 of the topic name, first 8 bytes
//	         [9:] the MLS ciphertext, untouched
//
// tagKey and sealKey come from one secret the MLS exporter gives every member
// at the epoch (ExportLabel). The header is the associated data, so neither
// the day nor the tag can be changed without the bundle failing to open: a
// replay cannot be re-stamped into the freshness window. The tag rotates with
// the day and with every epoch, so a listener cannot follow a guild across
// days or recognise it at all; it can count one tag's bundles in one day.
//
// A fragment, when a bundle is larger than a link's frame:
//
//	[0]      0xC4
//	[1:3]    day, copied from the bundle
//	[3:11]   tag, copied from the bundle
//	[11:19]  set              random, shared by a bundle's fragments
//	[19]     index
//	[20]     count
//	[21:n-8] a slice of the sealed bundle
//	[n-8:]   HMAC-SHA256(fragKey, [0:n-8])[:8]
//
// The fragment MAC is what keys a fragment set under the seal: a fragment
// that does not verify under a member's key never enters reassembly, so
// nobody outside the epoch can plant a fragment that poisons a set and
// costs the real bundle.
const (
	kindBundle   = 0xC3
	kindFragment = 0xC4

	tagLen        = 8
	nonceLen      = 12
	refLen        = 8
	headerLen     = 1 + 2 + tagLen + nonceLen // 23
	innerHead     = 1 + refLen                // 9
	fragHeaderLen = 1 + 2 + tagLen + 8 + 1 + 1
	fragMACLen    = 8
	maxFragments  = 255

	// ExportLabel names the MLS exporter output the link keys come from.
	ExportLabel = "concord offgrid link v1"
	// ExportLen is how many bytes of it are taken.
	ExportLen = 32

	// MaxAgeDays is how long a bundle stays deliverable. A week covers a
	// stick carried across a border; past that the epoch has likely moved.
	MaxAgeDays = 7
)

// Kind is what a bundle carries.
type Kind byte

const (
	KindMessage Kind = 1 // a guild channel message
	KindCommit  Kind = 2 // a guild membership commit
)

func (k Kind) valid() bool { return k == KindMessage || k == KindCommit }

var (
	ErrTooLarge  = errors.New("transport: bundle too large for this link")
	ErrMalformed = errors.New("transport: malformed frame")
	ErrOpen      = errors.New("transport: bundle does not open under this key")
)

// Today is the bundle day number for t.
func Today(t time.Time) uint16 { return uint16(t.UTC().Unix() / 86400) }

// fresh reports whether a bundle stamped day is inside its window on today.
// One day of clock skew forward is tolerated.
func fresh(day, today uint16) bool {
	return int(day) <= int(today)+1 && int(today)-int(day) <= MaxAgeDays
}

// EpochKey is one guild epoch's link keys, derived from its exporter secret.
type EpochKey struct {
	Epoch   uint64
	sum     [32]byte // SHA-256 of the exported secret, to tell two groups' epoch N apart
	tagKey  []byte
	fragKey []byte
	aead    cipher.AEAD
}

// NewEpochKey derives the link keys from secret, the ExportLen bytes the MLS
// exporter gave under ExportLabel at epoch.
func NewEpochKey(epoch uint64, secret []byte) (*EpochKey, error) {
	if len(secret) < ExportLen {
		return nil, fmt.Errorf("transport: exported secret is %d bytes, want %d", len(secret), ExportLen)
	}
	derive := func(info string) []byte {
		k, err := hkdf.Expand(sha256.New, secret, info, 32)
		if err != nil {
			panic(err) // only for a length SHA-256 cannot produce
		}
		return k
	}
	block, err := aes.NewCipher(derive("concord offgrid seal"))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &EpochKey{
		Epoch:   epoch,
		sum:     sha256.Sum256(secret),
		tagKey:  derive("concord offgrid tag"),
		fragKey: derive("concord offgrid fragment"),
		aead:    aead,
	}, nil
}

// Tag is the tag this epoch's bundles carry on day.
func (k *EpochKey) Tag(day uint16) [tagLen]byte {
	m := hmac.New(sha256.New, k.tagKey)
	var d [2]byte
	binary.BigEndian.PutUint16(d[:], day)
	m.Write(d[:])
	var tag [tagLen]byte
	copy(tag[:], m.Sum(nil))
	return tag
}

// TopicRef is how a sealed bundle names its topic.
func TopicRef(topic string) [refLen]byte {
	sum := sha256.Sum256([]byte("concord offgrid topic\x00" + topic))
	var r [refLen]byte
	copy(r[:], sum[:])
	return r
}

// Sealed is an opened bundle.
type Sealed struct {
	Day     uint16
	Kind    Kind
	Ref     [refLen]byte
	Payload []byte
}

// Seal builds a sealed bundle under k.
func Seal(k *EpochKey, day uint16, kind Kind, ref [refLen]byte, payload []byte) ([]byte, error) {
	if !kind.valid() || len(payload) == 0 {
		return nil, ErrMalformed
	}
	hdr := make([]byte, headerLen, headerLen+innerHead+len(payload)+k.aead.Overhead())
	hdr[0] = kindBundle
	binary.BigEndian.PutUint16(hdr[1:3], day)
	tag := k.Tag(day)
	copy(hdr[3:11], tag[:])
	if _, err := rand.Read(hdr[11:23]); err != nil {
		return nil, err
	}
	inner := make([]byte, innerHead+len(payload))
	inner[0] = byte(kind)
	copy(inner[1:9], ref[:])
	copy(inner[9:], payload)
	return k.aead.Seal(hdr, hdr[11:23], inner, hdr[:headerLen]), nil
}

// header reads a bundle's or fragment's day and tag without opening anything.
func header(frame []byte) (day uint16, tag [tagLen]byte, ok bool) {
	if len(frame) < 1+2+tagLen {
		return 0, tag, false
	}
	switch frame[0] {
	case kindBundle:
		if len(frame) < headerLen+innerHead+1+16 {
			return 0, tag, false
		}
	case kindFragment:
		if len(frame) < fragHeaderLen+1+fragMACLen {
			return 0, tag, false
		}
	default:
		return 0, tag, false
	}
	copy(tag[:], frame[3:11])
	return binary.BigEndian.Uint16(frame[1:3]), tag, true
}

// Open authenticates and decrypts a sealed bundle under k.
func Open(k *EpochKey, bundle []byte) (Sealed, error) {
	day, tag, ok := header(bundle)
	if !ok || bundle[0] != kindBundle {
		return Sealed{}, ErrMalformed
	}
	if tag != k.Tag(day) {
		return Sealed{}, ErrOpen
	}
	inner, err := k.aead.Open(nil, bundle[11:23], bundle[headerLen:], bundle[:headerLen])
	if err != nil {
		return Sealed{}, ErrOpen
	}
	if len(inner) <= innerHead || !Kind(inner[0]).valid() {
		return Sealed{}, ErrMalformed
	}
	s := Sealed{Day: day, Kind: Kind(inner[0]), Payload: inner[innerHead:]}
	copy(s.Ref[:], inner[1:9])
	return s, nil
}

// Fragment cuts a sealed bundle into frames of at most mtu bytes. A bundle
// that fits goes as one frame with no fragment header.
func Fragment(k *EpochKey, bundle []byte, mtu int) ([][]byte, error) {
	if len(bundle) <= mtu {
		return [][]byte{bundle}, nil
	}
	chunk := mtu - fragHeaderLen - fragMACLen
	if chunk <= 0 {
		return nil, ErrTooLarge
	}
	count := (len(bundle) + chunk - 1) / chunk
	if count > maxFragments {
		return nil, ErrTooLarge
	}
	var set [8]byte
	if _, err := rand.Read(set[:]); err != nil {
		return nil, err
	}
	frames := make([][]byte, 0, count)
	for i := range count {
		lo, hi := i*chunk, min((i+1)*chunk, len(bundle))
		f := make([]byte, fragHeaderLen, fragHeaderLen+hi-lo+fragMACLen)
		f[0] = kindFragment
		copy(f[1:11], bundle[1:11]) // day and tag
		copy(f[11:19], set[:])
		f[19] = byte(i)
		f[20] = byte(count)
		f = append(f, bundle[lo:hi]...)
		f = append(f, k.fragMAC(f)...)
		frames = append(frames, f)
	}
	return frames, nil
}

// FrameCount is how many frames a sealed bundle of n bytes needs at mtu, or 0
// if it cannot be sent there.
func FrameCount(n, mtu int) int {
	if n <= mtu {
		return 1
	}
	chunk := mtu - fragHeaderLen - fragMACLen
	if chunk <= 0 {
		return 0
	}
	if c := (n + chunk - 1) / chunk; c <= maxFragments {
		return c
	}
	return 0
}

func (k *EpochKey) fragMAC(body []byte) []byte {
	m := hmac.New(sha256.New, k.fragKey)
	m.Write(body)
	return m.Sum(nil)[:fragMACLen]
}

// verifyFragment reports whether a fragment was made under k.
func (k *EpochKey) verifyFragment(f []byte) bool {
	if len(f) < fragHeaderLen+1+fragMACLen || f[0] != kindFragment {
		return false
	}
	n := len(f) - fragMACLen
	return hmac.Equal(k.fragMAC(f[:n]), f[n:])
}

// Reassembler puts verified fragments back together. It is bounded in every
// direction a sender could push it: the number of half-finished sets, the
// bytes they hold, and how long one may wait for a fragment that never comes.
// Only fragments that verified under a member's key reach it.
type Reassembler struct {
	mu    sync.Mutex
	sets  map[setKey]*partial
	bytes int
	ttl   time.Duration
	max   int
	now   func() time.Time
	// done remembers sets that finished or were dropped, so a recorded
	// fragment of one, replayed, does not open a new set that would crowd
	// out a real one.
	done     map[setKey]struct{}
	doneRing []setKey
	doneNext int
}

type setKey struct {
	key *EpochKey
	set [8]byte
}

type partial struct {
	parts [][]byte
	have  int
	size  int
	first time.Time
}

const (
	maxBundleBytes = 1 << 20 // a commit is kilobytes; a chat line far less
	maxPendingSize = 8 << 20
	doneCap        = 1024
)

// NewReassembler holds at most max unfinished sets, each for at most ttl.
func NewReassembler(max int, ttl time.Duration) *Reassembler {
	return &Reassembler{sets: map[setKey]*partial{}, ttl: ttl, max: max, now: time.Now,
		done: map[setKey]struct{}{}, doneRing: make([]setKey, doneCap)}
}

// Add takes one fragment already verified under k and returns the sealed
// bundle when its last fragment arrives, or nil while the set is incomplete.
func (r *Reassembler) Add(k *EpochKey, f []byte) ([]byte, error) {
	if !k.verifyFragment(f) {
		return nil, ErrOpen
	}
	var set [8]byte
	copy(set[:], f[11:19])
	idx, count := int(f[19]), int(f[20])
	body := f[fragHeaderLen : len(f)-fragMACLen]
	if count < 2 || idx >= count || len(body)*count > maxBundleBytes+len(body) {
		return nil, ErrMalformed
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for sk, p := range r.sets {
		if now.Sub(p.first) > r.ttl {
			r.drop(sk)
		}
	}
	sk := setKey{k, set}
	if _, finished := r.done[sk]; finished {
		return nil, nil
	}
	p := r.sets[sk]
	if p == nil {
		for len(r.sets) >= r.max {
			r.evictLeastComplete(sk)
		}
		p = &partial{parts: make([][]byte, count), first: now}
		r.sets[sk] = p
	}
	if len(p.parts) != count {
		return nil, ErrMalformed
	}
	// The byte bound holds on every part, not only when a set opens.
	for p.parts[idx] == nil && r.bytes+len(body) > maxPendingSize && len(r.sets) > 1 {
		r.evictLeastComplete(sk)
	}
	if p.parts[idx] == nil && r.bytes+len(body) > maxPendingSize {
		return nil, ErrTooLarge
	}
	if p.parts[idx] == nil {
		p.parts[idx] = append([]byte(nil), body...)
		p.have++
		p.size += len(body)
		r.bytes += len(body)
	}
	if p.have < count {
		return nil, nil
	}
	r.drop(sk)
	whole := make([]byte, 0, p.size)
	for _, part := range p.parts {
		whole = append(whole, part...)
	}
	return whole, nil
}

func (r *Reassembler) drop(sk setKey) {
	if p := r.sets[sk]; p != nil {
		r.bytes -= p.size
		delete(r.sets, sk)
	}
	if _, ok := r.done[sk]; !ok {
		if old := r.doneRing[r.doneNext]; old.key != nil {
			delete(r.done, old)
		}
		r.doneRing[r.doneNext] = sk
		r.doneNext = (r.doneNext + 1) % len(r.doneRing)
		r.done[sk] = struct{}{}
	}
}

// evictLeastComplete drops the set furthest from finishing, the newest of
// those on a tie, never keep: a flood of one-fragment sets goes before a real
// bundle that is nearly whole.
func (r *Reassembler) evictLeastComplete(keep setKey) {
	var victim setKey
	var vp *partial
	for sk, p := range r.sets {
		if sk == keep {
			continue
		}
		if vp == nil || p.have*len(vp.parts) < vp.have*len(p.parts) ||
			(p.have*len(vp.parts) == vp.have*len(p.parts) && p.first.After(vp.first)) {
			victim, vp = sk, p
		}
	}
	if vp == nil {
		return
	}
	r.drop(victim)
}
