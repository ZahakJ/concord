package store

import (
	"strings"

	"github.com/ZahakJ/concord/internal/domain"
	"testing"
	"time"
)

func v2Token(id string) string {
	return "[file](concord://file/v2/" + id + "/" + strings.Repeat("K", 43) + "/123456789/" + strings.Repeat("e", 64) + "/dmlkZW8vbXA0/bmFtZQ/)"
}

// A v2 (large) file token names its file id, like every other token.
func TestBlobIDsInReadsLargeFileTokens(t *testing.T) {
	a, b := blobID('a'), blobID('b')
	got := BlobIDsIn(imageToken(a) + " and " + v2Token(b))
	if strings.Join(got, ",") != a+","+b {
		t.Fatalf("BlobIDsIn = %v", got)
	}
}

// A large file's row records its size, chunk count, state and role; the
// verified chunk count moves as chunks arrive and the file completes.
func TestLargeFileRows(t *testing.T) {
	s := completeStore(t)
	id := blobID('a')
	if _, ok, _ := s.LargeFile(id); ok {
		t.Fatal("a row before any was added")
	}
	if err := s.AddLargeFile(LargeFileRow{ID: id, Size: 5 << 20, Chunks: 5, Role: LargeFileReceived}); err != nil {
		t.Fatal(err)
	}
	r, ok, err := s.LargeFile(id)
	if err != nil || !ok || r.Size != 5<<20 || r.Chunks != 5 || r.Have != 0 || r.State != LargeFilePartial || r.Role != LargeFileReceived {
		t.Fatalf("row = %+v %v %v", r, ok, err)
	}
	// Adding the same file again changes nothing.
	if err := s.AddLargeFile(LargeFileRow{ID: id, Size: 1, Chunks: 1, Role: LargeFileSent, State: LargeFileComplete}); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.LargeFile(id); r.Size != 5<<20 || r.Role != LargeFileReceived {
		t.Fatalf("a second add replaced the row: %+v", r)
	}
	if err := s.SetLargeFileHave(id, 3); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.LargeFile(id); r.Have != 3 || r.State != LargeFilePartial {
		t.Fatalf("after 3 of 5: %+v", r)
	}
	if err := s.SetLargeFileHave(id, 5); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.LargeFile(id); r.Have != 5 || r.State != LargeFileComplete {
		t.Fatalf("after 5 of 5: %+v", r)
	}
	before, _, _ := s.LargeFile(id)
	time.Sleep(2 * time.Millisecond)
	s.TouchLargeFile(id)
	if r, _, _ := s.LargeFile(id); r.Used <= before.Used {
		t.Fatal("TouchLargeFile did not move the recency")
	}
	rows, err := s.LargeFiles()
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("LargeFiles = %v %v", rows, err)
	}
	if total, _ := s.LargeFileBytes(); total != 5*(1<<20+16) {
		t.Fatalf("LargeFileBytes = %d", total)
	}
	if err := s.DeleteLargeFile(id); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.LargeFile(id); ok {
		t.Fatal("deleted row still there")
	}
}

// A large file goes with the last message that names it, exactly as a blob
// does: its row is deleted, its id banned, and it is not added again.
func TestALargeFileGoesWithItsLastMessage(t *testing.T) {
	s := completeStore(t)
	id := blobID('f')
	if err := s.AddLargeFile(LargeFileRow{ID: id, Size: 3 << 20, Chunks: 3, Role: LargeFileReceived}); err != nil {
		t.Fatal(err)
	}
	m := saveBody(t, s, "a film "+v2Token(id))
	if !s.BlobServable(id) {
		t.Fatal("a held message names the file, but it is not servable")
	}
	banned, err := s.ReleaseBlobs(m.ID)
	if err != nil || len(banned) != 1 || banned[0] != id {
		t.Fatalf("ReleaseBlobs = %v %v", banned, err)
	}
	if _, ok, _ := s.LargeFile(id); ok {
		t.Fatal("the released file's row stayed")
	}
	if !s.BlobBanned(id) || s.BlobServable(id) {
		t.Fatal("the released file is not banned")
	}
	if err := s.AddLargeFile(LargeFileRow{ID: id, Size: 3 << 20, Chunks: 3, Role: LargeFileReceived}); err == nil {
		t.Fatal("a banned file was added again")
	}
	if _, ok, _ := s.LargeFile(id); ok {
		t.Fatal("a banned file has a row")
	}
}

// Eviction candidates: complete files only, least recently used first, and
// never one the caller says is busy.
func TestLargeFileEvictionOrder(t *testing.T) {
	s := completeStore(t)
	ids := []string{blobID('1'), blobID('2'), blobID('3'), blobID('4')}
	for i, id := range ids {
		if err := s.AddLargeFile(LargeFileRow{ID: id, Size: int64(i+1) << 20, Chunks: int64(i + 1), Role: LargeFileReceived}); err != nil {
			t.Fatal(err)
		}
		if i != 2 { // the third stays partial
			if err := s.SetLargeFileHave(id, int64(i+1)); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	s.TouchLargeFile(ids[0]) // now the most recent
	got, err := s.LargeFileEvictable(func(id string) bool { return id == ids[3] })
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != ids[1] || got[1].ID != ids[0] {
		var names []string
		for _, r := range got {
			names = append(names, r.ID[:1])
		}
		t.Fatalf("evictable = %v, want 2 then 1 (1 was touched last, 3 is partial, 4 busy)", names)
	}
}

// G1 M2: the large files no held, undeleted message names (and no scheduled
// send) are orphans; staged ones are the sender's in-flight work and are not.
func TestOrphanLargeFiles(t *testing.T) {
	s := completeStore(t)
	named, deletedOnly, none, staged, queued := blobID('1'), blobID('2'), blobID('3'), blobID('4'), blobID('5')
	for _, id := range []string{named, deletedOnly, none, queued} {
		if err := s.AddLargeFile(LargeFileRow{ID: id, Size: 1 << 20, Chunks: 1, Have: 1, Role: LargeFileReceived}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddLargeFile(LargeFileRow{ID: staged, Size: 1 << 20, Chunks: 1, Have: 1, State: LargeFileStaged, Role: LargeFileSent}); err != nil {
		t.Fatal(err)
	}
	saveBody(t, s, "a film "+v2Token(named))
	gone := saveBody(t, s, "deleted "+v2Token(deletedOnly))
	if _, _, err := s.MarkDeleted(gone.ID, []byte("alice-key"), true); err != nil {
		t.Fatal(err)
	}
	if err := s.AddScheduledSend(ScheduledSend{ID: "q1", ChannelID: "chan-1", Content: "later " + v2Token(queued), FireAt: 1, Created: 1}); err != nil {
		t.Fatal(err)
	}
	got, err := s.OrphanLargeFiles()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{deletedOnly: true, none: true}
	if len(got) != len(want) {
		t.Fatalf("orphans %v, want %v", got, want)
	}
	for _, id := range got {
		if !want[id] {
			t.Fatalf("orphan %s should be kept", id[:1])
		}
	}
	// With the index incomplete nothing is called an orphan.
	s2, _ := openTestStore(t)
	if _, err := s2.OrphanLargeFiles(); err == nil {
		t.Fatal("orphans listed before the index is complete")
	}
}

// G1 M2.4: a staged file whose message went out (the send's state update
// failed) becomes a sent file, not something the start sweep deletes.
func TestStagedFileNamedByAMessageIsPromoted(t *testing.T) {
	s := completeStore(t)
	sent, unsent := blobID('6'), blobID('7')
	for _, id := range []string{sent, unsent} {
		if err := s.AddLargeFile(LargeFileRow{ID: id, Size: 1 << 20, Chunks: 1, Have: 1, State: LargeFileStaged, Role: LargeFileSent}); err != nil {
			t.Fatal(err)
		}
	}
	saveBody(t, s, v2Token(sent))
	if n, err := s.PromoteNamedStaged(); err != nil || n != 1 {
		t.Fatalf("PromoteNamedStaged = %d, %v", n, err)
	}
	if r, _, _ := s.LargeFile(sent); r.State != LargeFileComplete || r.Role != LargeFileSent {
		t.Fatalf("sent file %+v", r)
	}
	if r, _, _ := s.LargeFile(unsent); r.State != LargeFileStaged {
		t.Fatalf("unsent file %+v", r)
	}
}

// G1 M3: usage is what the chunks take on disk, not the plaintext size; a
// partial file's unfetched remainder is reported for reservation.
func TestLargeFileDiskAccounting(t *testing.T) {
	s := completeStore(t)
	tiny, part := blobID('8'), blobID('9')
	s.AddLargeFile(LargeFileRow{ID: tiny, Size: 1, Chunks: 1, Have: 1, Role: LargeFileReceived})
	s.AddLargeFile(LargeFileRow{ID: part, Size: 10<<20 - 5, Chunks: 10, Have: 4, Role: LargeFileReceived})
	const sealed = 1<<20 + 16
	if n, _ := s.LargeFileBytes(); n != 11*sealed {
		t.Fatalf("LargeFileBytes = %d, want %d", n, 11*sealed)
	}
	if n, _ := s.LargeFilePending(); n != 6*sealed {
		t.Fatalf("LargeFilePending = %d, want %d", n, 6*sealed)
	}
}

// G1 S3: the messages naming a file are looked for in the asked channel and
// among undeleted rows, however many other rows name it.
func TestMessagesNamingBlobInChannel(t *testing.T) {
	s := completeStore(t)
	id := blobID('a')
	for i := 0; i < 40; i++ {
		m, _ := domain.NewMessage("chan-spam", []byte("mallory"), "copy "+v2Token(id))
		if _, err := s.SaveMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	real, _ := domain.NewMessage("chan-real", []byte("alice"), "the film "+v2Token(id))
	if _, err := s.SaveMessage(real); err != nil {
		t.Fatal(err)
	}
	got, err := s.MessagesNamingBlobIn(id, "chan-real", 4)
	if err != nil || len(got) != 1 || got[0] != real.ID {
		t.Fatalf("MessagesNamingBlobIn = %v %v", got, err)
	}
}

// G1 S5: a file this device sent is never evicted to make room.
func TestSentFilesAreNotEvictable(t *testing.T) {
	s := completeStore(t)
	sent, recv := blobID('b'), blobID('c')
	s.AddLargeFile(LargeFileRow{ID: sent, Size: 1, Chunks: 1, Have: 1, State: LargeFileComplete, Role: LargeFileSent})
	s.AddLargeFile(LargeFileRow{ID: recv, Size: 1, Chunks: 1, Have: 1, Role: LargeFileReceived})
	got, _ := s.LargeFileEvictable(nil)
	if len(got) != 1 || got[0].ID != recv {
		t.Fatalf("evictable %v", got)
	}
}
