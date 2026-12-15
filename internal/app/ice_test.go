package app

import (
	"encoding/json"
	"testing"
)

// TestNoIceNamesNoServer: this layer reports what the rendezvous offers
// and nothing else. A public STUN server is added, or not, by the frontend,
// where the user's "No third-party call servers" switch lives; a server named
// here would get past that switch. The frontend reads iceServers as a list, so
// it must stay one in JSON, and the reason it is empty goes with it.
func TestNoIceNamesNoServer(t *testing.T) {
	for _, status := range []string{IceNoRendezvous, IceNotOffered, IceUnreachable} {
		cfg := noIce(status)
		if n := len(cfg.IceServers); n != 0 {
			t.Fatalf("%s: the fallback ICE configuration names %d server(s): %+v", status, n, cfg.IceServers)
		}
		if cfg.RelayAvailable {
			t.Fatalf("%s: the fallback claims a relay it does not have", status)
		}
		b, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if want := `{"iceServers":[],"relayAvailable":false,"status":"` + status + `"}`; string(b) != want {
			t.Fatalf("fallback marshals as %s, want %s", b, want)
		}
	}
}
