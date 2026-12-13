package discord

import (
	"bytes"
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

func FuzzSkimFrame(f *testing.F) {
	for _, s := range []string{
		`{"t":"GUILD_CREATE","s":7,"op":0,"d":{"id":"1200000000000000001","channels":[]}}`,
		`{"op":0,"s":9,"t":"MESSAGE_CREATE","d":{"guild_id":"1","content":"a\"b}"}}`,
		`{"op":11}`, `{`, `{"op":0,"s":1,"t":"X","d":[[[[[[`, `{"d":{"id":"1"}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		fr, err := skimFrame(bytes.NewReader(b))
		if err != nil {
			return
		}
		if fr.Op != opDispatch || fr.T == nil || !eventNameRe.MatchString(*fr.T) || fr.S == nil || *fr.S <= 0 || !fr.skipped || fr.D != nil {
			t.Fatalf("a skim passed what is not a dispatch: %q", b)
		}
		if fr.guild != "" && !snowflake(fr.guild) {
			t.Fatalf("a skim kept a guild that is not an id: %q", fr.guild)
		}
	})
}
