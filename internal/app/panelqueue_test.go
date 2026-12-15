package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/panel"
	"github.com/ZahakJ/concord/internal/store"
)

// A frame is bounded by bytes as well as by count: sixteen items of ordinary
// size are past the 16 KiB every receiver drops a frame over, and a frame the
// sender cannot send is a write that reaches nobody live.
func TestPanelFramePacksByBytes(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	sig := make([]byte, 64)
	var queue []panel.Cell
	for i := 0; i < 40; i++ {
		queue = append(queue, panel.Cell{
			Panel: "p1", Author: key, Slot: uint16(16 + i), Rev: 1, Kind: panel.KindItem,
			Body: []byte(`{"t":"` + strings.Repeat("x", 900) + `"}`), Sig: sig,
		})
	}
	queue = append(queue[:3:3], append([]panel.Cell{{Panel: "p2", Author: key, Slot: 16, Rev: 1, Kind: panel.KindItem, Sig: sig}}, queue[3:]...)...)
	var sent []panel.Cell
	frames := 0
	for len(queue) > 0 {
		before := len(queue)
		frame, rest := nextPanelFrame(queue)
		if len(frame) == 0 || len(frame)+len(rest) != before {
			t.Fatalf("a frame of %d cells and %d left, from %d", len(frame), len(rest), before)
		}
		if len(frame) > panel.MaxCellsFrame {
			t.Fatalf("a frame of %d cells", len(frame))
		}
		raw, _ := json.Marshal(panelFrame{C: frame})
		if len(raw) > panel.MaxFrameBytes {
			t.Fatalf("a frame of %d cells is %d bytes, over the %d every receiver drops", len(frame), len(raw), panel.MaxFrameBytes)
		}
		for _, c := range frame {
			if c.Panel != frame[0].Panel {
				t.Fatal("one frame holds two panels' cells")
			}
		}
		sent = append(sent, frame...)
		queue = rest
		frames++
	}
	if len(sent) != 41 {
		t.Fatalf("%d of 41 cells left the queue", len(sent))
	}
	// Within one panel the cells leave in the order they were written.
	last := -1
	for _, c := range sent {
		if c.Panel == "p1" {
			if int(c.Slot) <= last {
				t.Fatalf("slot %d left after slot %d", c.Slot, last)
			}
			last = int(c.Slot)
		}
	}
	// Small cells still fill a frame by count.
	var small []panel.Cell
	for i := 0; i < 20; i++ {
		small = append(small, panel.Cell{Panel: "p", Author: key, Slot: uint16(16 + i), Rev: 1, Kind: panel.KindItem, Body: []byte(`{"t":"x"}`), Sig: sig})
	}
	if frame, rest := nextPanelFrame(small); len(frame) != panel.MaxCellsFrame || len(rest) != 4 {
		t.Fatalf("small cells: a frame of %d, %d left", len(frame), len(rest))
	}
	// The largest single cell an envelope allows is a frame by itself.
	big := panel.Cell{Panel: strings.Repeat("a", panel.MaxPanelID), Author: key, Slot: 65535, Rev: ^uint64(0), Kind: strings.Repeat("k", panel.MaxKindLen), At: -1 << 62, Body: make([]byte, panel.MaxOtherBody), Sig: sig}
	raw, _ := json.Marshal(panelFrame{C: []panel.Cell{big}})
	if len(raw) > panel.MaxFrameBytes {
		t.Fatalf("one cell at the envelope's caps is %d bytes, over a frame", len(raw))
	}
}

// The sender's limit sits inside the receiver's with room on both axes.
func TestPanelSendLimitInsideReceive(t *testing.T) {
	if panelSendFrames >= panelRecvFrames || panelSendWindow <= panelRecvWindow {
		t.Fatalf("sender %d per %v is not inside receiver %d per %v", panelSendFrames, panelSendWindow, panelRecvFrames, panelRecvWindow)
	}
}

// docs/CHANNEL-PANELS.md §10 rests on this: a panel frame is an action and
// never a stored or synced row, so a build without the action (which reads
// wireMessageKind as "a synced kind or an action it knows") drops the frame
// before storing anything, and no build serves one as history.
func TestPanelFrameIsNeverARow(t *testing.T) {
	if store.IsSyncedKind(panelCellKind) {
		t.Fatal("panel_cell is a synced kind: older builds would store each frame as a row")
	}
	if !isMessageAction(panelCellKind) || !wireMessageKind(panelCellKind) {
		t.Fatal("panel_cell is not an action here")
	}
}
