package bridgecmd

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// Every log line of the bridge process passes the redactor (review 21, E6).
func TestBridgeLogIsRedacted(t *testing.T) {
	const tok = "MTEwMDAwMDAwMDAwMDAwMDAwMQ.GabcdE.abcdefghijklmnopqrstuvwxyz0123456789ABCD"
	var buf bytes.Buffer
	l := log.New(RedactWriter{&buf}, "", 0)
	l.Printf("some library said: Authorization: Bot %s", tok)
	if strings.Contains(buf.String(), tok) || !strings.Contains(buf.String(), "[redacted]") {
		t.Fatalf("logged %q", buf.String())
	}
}
