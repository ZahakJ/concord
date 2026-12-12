package bridge

import (
	"context"
	"slices"
	"testing"
)

// A peek's signals go to the page that is peeking, or, for a room this node
// is in, to the page holding the call (which serves it). A mesh blob still
// goes only to the call's holder.
func TestPeekSignalsGoToThePeekingPage(t *testing.T) {
	b := New(context.Background())
	v := b.voice()
	v.mu.Lock()
	v.rooms["inroom"] = "call-page"
	v.peeks["peeked"] = "peek-page"
	v.mu.Unlock()

	if got := b.VoiceSignalClientsFor(VoiceSignal{ChannelID: "peeked", Kind: "peek"}); !slices.Equal(got, []string{"peek-page"}) {
		t.Errorf("peek signal for a peeked room went to %v", got)
	}
	if got := b.VoiceSignalClientsFor(VoiceSignal{ChannelID: "inroom", Kind: "peek"}); !slices.Equal(got, []string{"call-page"}) {
		t.Errorf("peek signal for our room went to %v", got)
	}
	// A mesh blob for a room this node only peeks at goes to nobody in
	// particular (the old rule: no holder), never specially to the peek page.
	if got := b.VoiceSignalClientsFor(VoiceSignal{ChannelID: "inroom", Kind: "mesh"}); !slices.Equal(got, []string{"call-page"}) {
		t.Errorf("mesh signal went to %v", got)
	}
	if got := b.VoiceSignalClients("inroom"); !slices.Equal(got, []string{"call-page"}) {
		t.Errorf("VoiceSignalClients changed: %v", got)
	}
}

// Ending a peek is allowed behind the App Lock gate (it only stops
// something); starting one is not. Saying what a call shares passes while in
// a call, like the call's other signalling.
func TestPeekMethodsBehindTheGate(t *testing.T) {
	b := New(context.Background())
	if !b.gateAllows("UnpeekVoice") {
		t.Error("UnpeekVoice refused behind the gate")
	}
	if b.gateAllows("PeekVoice") {
		t.Error("PeekVoice allowed behind the gate")
	}
}
