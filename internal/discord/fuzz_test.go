package discord

import (
	"encoding/json"
	"testing"
)

func FuzzGatewayPayload(f *testing.F) {
	for _, s := range []string{
		`{"op":10,"d":{"heartbeat_interval":41250}}`,
		`{"op":0,"s":1,"t":"READY","d":{"session_id":"abc","resume_gateway_url":"wss://gateway.discord.gg","user":{"id":"1","bot":true}}}`,
		`{"op":11}`, `{"op":9,"d":false}`, `{"op":7,"d":null}`, `{"op":0,"s":2,"t":"MESSAGE_CREATE","d":{}}`,
		`{"op":0}`, `{}`, `null`, `{"op":"0"}`, `{"op":1e999}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		fr, err := decodeFrame(b)
		if err != nil {
			return
		}
		switch fr.Op {
		case opDispatch:
			if fr.T == nil || fr.S == nil || *fr.S <= 0 || !eventNameRe.MatchString(*fr.T) {
				t.Fatalf("a dispatch passed without a name or sequence: %q", b)
			}
		case opHeartbeat, opReconnect, opInvalidSession, opHello, opHeartbeatACK:
		default:
			t.Fatalf("op %d passed", fr.Op)
		}
	})
}

func FuzzMessageJSON(f *testing.F) {
	f.Add([]byte(message("1500000000000000001", "1300000000000000001", "hello")))
	f.Add([]byte(`{"id":"1","channel_id":"2","timestamp":"2026-12-13T10:00:00Z","author":{"id":"3"},"attachments":[{"id":"4","url":"https://cdn.discordapp.com/x","filename":"a.png","size":3}],"reactions":[{"count":2,"emoji":{"name":"x"}}]}`))
	f.Add([]byte(`{"id":"1","channel_id":"2","timestamp":"bad","author":{"id":"3"}}`))
	f.Add([]byte(`{"id":"1","channel_id":"2","timestamp":"2026-12-13T10:00:00Z","author":{"id":"3"},"content":"\u0000"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := DecodeMessage(b)
		if err != nil {
			return
		}
		if err := m.validate(); err != nil {
			t.Fatalf("a decoded message fails its own check: %v", err)
		}
		// What passed survives a round trip and passes again.
		again, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeMessage(again); err != nil {
			t.Fatalf("a message that passed fails after a round trip: %v\n%s", err, again)
		}
	})
}
