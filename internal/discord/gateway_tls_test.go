package discord

import (
	"slices"
	"testing"
)

// The gateway offers HTTP/1.1 only, whatever the REST transport has done to
// the shared config. Before the fix the gateway dialled with the shared
// config, which net/http had extended with "h2" on its first request, and
// Discord answered the upgrade in HTTP/2.
func TestGatewayOffersHTTP1Only(t *testing.T) {
	c := newClient(Token{}, "https://discord.com/api/v10", func(string) bool { return true }, nil)
	c.tls.NextProtos = append(c.tls.NextProtos, "h2", "http/1.1") // what net/http does to it
	got := c.gatewayTLS().NextProtos
	if !slices.Equal(got, []string{"http/1.1"}) {
		t.Fatalf("gateway ALPN %v, want only http/1.1", got)
	}
	if !slices.Contains(c.tls.NextProtos, "h2") {
		t.Fatal("the REST config was changed by the gateway's copy")
	}
}
