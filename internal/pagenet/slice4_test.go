package pagenet

import (
	"bytes"
	"testing"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// TestWriteSessionReadsOnlyItsOwn (slice 4: the owner's device reads its
// own heads in a write session, never a read session, §3.5, §3.6 rule 2).
// GetOwn takes the slot's key, so the head it reads is the one the session
// wrote; the session sends `get` and nothing a read session has besides,
// and no read session is opened.
func TestWriteSessionReadsOnlyItsOwn(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	buyAndSpend(t, w.d, w.clk, w.code(t), o.A)
	ws, err := w.d.OpenWrite(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if err := ws.AddSlot(tctx(t), o.A, o.W, 2); err != nil {
		t.Fatal(err)
	}
	head := o.room(t, 1, w.clk.Now())
	if err := ws.PutHead(tctx(t), o.W, head, 1); err != nil {
		t.Fatal(err)
	}
	got, err := ws.GetOwn(tctx(t), o.W, pagestore.HeadName, 1<<20)
	if err != nil || !bytes.Equal(got, head) {
		t.Fatalf("own head: %v", err)
	}
	if _, err := pages.ParseRoom(got, o.slot()); err != nil {
		t.Fatal(err)
	}
	ids, kinds, verbs := w.tr.sessions()
	last := ids[len(ids)-1]
	if kinds[last] != KindWrite || verbs[last][len(verbs[last])-1] != pagestore.VerbGet {
		t.Fatalf("session %v %v", kinds[last], verbs[last])
	}
	for _, id := range ids {
		if kinds[id] == KindRead {
			t.Fatal("a read session was opened")
		}
		for _, v := range verbs[id] {
			if v == pagestore.VerbHeads {
				t.Fatal("heads was asked")
			}
		}
	}
}
