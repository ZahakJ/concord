package transport

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"testing"
)

func testKey(t *testing.T, epoch uint64) *EpochKey {
	t.Helper()
	secret := make([]byte, ExportLen)
	_, _ = rand.Read(secret)
	k, err := NewEpochKey(epoch, secret)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpenRoundTrip(t *testing.T) {
	k := testKey(t, 4)
	ref := TopicRef("chan")
	ct := []byte("an MLS ciphertext, opaque here")
	b, err := Seal(k, 20000, KindMessage, ref, ct)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, ct) || bytes.Contains(b, ref[:]) {
		t.Fatal("the ciphertext or its topic is readable in the sealed bundle")
	}
	s, err := Open(k, b)
	if err != nil {
		t.Fatal(err)
	}
	if s.Day != 20000 || s.Kind != KindMessage || s.Ref != ref || !bytes.Equal(s.Payload, ct) {
		t.Fatalf("opened %+v", s)
	}
	if _, err := Open(testKey(t, 4), b); err == nil {
		t.Fatal("a bundle opened under another epoch's key")
	}
}

// The day and the tag are the associated data. A replay re-stamped into the
// freshness window, with the tag recomputed for the new day, must not open.
func TestHeaderIsBoundToTheSeal(t *testing.T) {
	k := testKey(t, 1)
	b, _ := Seal(k, 20000, KindMessage, TopicRef("chan"), []byte("ct"))

	restamped := append([]byte(nil), b...)
	binary.BigEndian.PutUint16(restamped[1:3], 20009)
	tag := k.Tag(20009)
	copy(restamped[3:11], tag[:])
	if _, err := Open(k, restamped); err == nil {
		t.Fatal("a bundle re-stamped to another day still opened")
	}
	for i := range headerLen {
		bad := append([]byte(nil), b...)
		bad[i] ^= 1
		if _, err := Open(k, bad); err == nil {
			t.Fatalf("flipping header byte %d left the bundle openable", i)
		}
	}
}

// The tag comes from the epoch's exported secret and the day: it rotates with
// both, and knowing a topic name (a hash of the group id, which MLS frames
// carry in the clear) does not give it.
func TestTagIsFromTheExportAndTheDay(t *testing.T) {
	a := testKey(t, 1)
	if a.Tag(20000) == a.Tag(20001) {
		t.Fatal("tag does not rotate with the day")
	}
	if a.Tag(20000) == testKey(t, 2).Tag(20000) {
		t.Fatal("tag does not change with the epoch's secret")
	}
	b1, _ := Seal(a, 20000, KindMessage, TopicRef("one channel"), []byte("x"))
	b2, _ := Seal(a, 20000, KindCommit, TopicRef("another topic"), []byte("y"))
	if !bytes.Equal(b1[3:11], b2[3:11]) {
		t.Fatal("tag depends on the topic: channels of one guild are told apart on the air")
	}
}

func TestFragmentsReassemble(t *testing.T) {
	k := testKey(t, 1)
	payload := make([]byte, 900)
	_, _ = rand.Read(payload)
	b, _ := Seal(k, 20000, KindMessage, TopicRef("c"), payload)
	frames, err := Fragment(k, b, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != FrameCount(len(b), 200) || len(frames) < 2 {
		t.Fatalf("%d frames, FrameCount says %d", len(frames), FrameCount(len(b), 200))
	}
	r := NewReassembler(8, 60e9)
	var whole []byte
	for i := len(frames) - 1; i >= 0; i-- { // out of order
		if len(frames[i]) > 200 {
			t.Fatalf("frame %d is %d bytes", i, len(frames[i]))
		}
		w, err := r.Add(k, frames[i])
		if err != nil {
			t.Fatal(err)
		}
		if w != nil {
			whole = w
		}
	}
	if !bytes.Equal(whole, b) {
		t.Fatal("reassembled bundle differs")
	}
}

// A fragment made without the epoch's key, carrying a real set's id and an
// index the set still lacks, is refused before it can take that slot. Were it
// taken, the real fragment would be ignored as a duplicate and the bundle
// would never open.
func TestForgedFragmentCannotKillABundle(t *testing.T) {
	k := testKey(t, 1)
	payload := make([]byte, 600)
	b, _ := Seal(k, 20000, KindMessage, TopicRef("c"), payload)
	frames, _ := Fragment(k, b, 200)

	forged := append([]byte(nil), frames[0]...)
	for i := fragHeaderLen; i < len(forged); i++ {
		forged[i] = 0xAA // junk body, junk MAC
	}
	other := testKey(t, 1) // a stranger's key, or another guild's
	forgedOther := append([]byte(nil), frames[0][:fragHeaderLen]...)
	forgedOther = append(forgedOther, bytes.Repeat([]byte{0x55}, 50)...)
	forgedOther = append(forgedOther, other.fragMAC(forgedOther)...)

	r := NewReassembler(8, 60e9)
	for _, f := range [][]byte{forged, forgedOther} {
		if _, err := r.Add(k, f); err == nil {
			t.Fatal("a forged fragment was taken into reassembly")
		}
	}
	var whole []byte
	for _, f := range frames {
		if w, _ := r.Add(k, f); w != nil {
			whole = w
		}
	}
	if s, err := Open(k, whole); err != nil || !bytes.Equal(s.Payload, payload) {
		t.Fatalf("the real bundle did not survive a forged fragment: %v", err)
	}
}

func TestPackRoundTrip(t *testing.T) {
	frames := [][]byte{[]byte("one"), bytes.Repeat([]byte{7}, 300)}
	got, err := DecodePack(EncodePack(frames))
	if err != nil || len(got) != 2 || !bytes.Equal(got[1], frames[1]) {
		t.Fatalf("pack round trip: %v", err)
	}
	if _, err := DecodePack([]byte("CONCORD-BUNDLES/1\n\x03abc")); err == nil {
		t.Fatal("a pack of the unsealed format was read")
	}
}

// A recorded fragment of a finished set, replayed, opens nothing, and a flood
// of one-fragment sets crowds out each other before a bundle nearly whole.
func TestReplayedFragmentsCannotCrowdOutABundle(t *testing.T) {
	k := testKey(t, 1)
	mk := func() [][]byte {
		b, _ := Seal(k, 20000, KindMessage, TopicRef("c"), make([]byte, 600))
		f, _ := Fragment(k, b, 200)
		return f
	}
	r := NewReassembler(4, 60e9)
	old := mk()
	for _, f := range old {
		_, _ = r.Add(k, f)
	}
	if w, _ := r.Add(k, old[0]); w != nil || len(r.sets) != 0 {
		t.Fatal("a replayed fragment of a finished set opened a new one")
	}
	real := mk()
	for _, f := range real[:len(real)-1] {
		_, _ = r.Add(k, f)
	}
	for range 20 { // recorded first fragments of other sets
		_, _ = r.Add(k, mk()[0])
	}
	w, _ := r.Add(k, real[len(real)-1])
	if w == nil {
		t.Fatal("a flood of one-fragment sets evicted a bundle one fragment from whole")
	}
}

func TestSameEpochNewSecretReplacesTheKey(t *testing.T) {
	secret := make([]byte, ExportLen)
	r := NewKeyring(func([]byte) (uint64, []byte, error) { return 5, secret, nil })
	a, _ := r.Capture([]byte("g"))
	secret = append([]byte(nil), secret...)
	secret[0] = 1
	b, _ := r.Capture([]byte("g"))
	if a == b || r.Newest([]byte("g")) != b || r.Key([]byte("g"), 5) != b {
		t.Fatal("a group made again at the same epoch number kept sealing under the old key")
	}
}
