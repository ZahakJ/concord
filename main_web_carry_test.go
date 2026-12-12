//go:build !wails && !windows

package main

import (
	"os"
	"strconv"
	"testing"

	"github.com/ZahakJ/concord/internal/bridge"
)

// The other half of bridge.carryToken: the new image takes the token from the
// descriptor, closes it, and keeps the variable from reaching anything it
// starts. A descriptor that does not carry a token is ignored.
func TestARestartedCoreTakesTheCarriedToken(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString(tok)
	w.Close()
	t.Setenv(bridge.TokenFDEnv, strconv.Itoa(int(r.Fd())))
	if got := carriedToken(); got != tok {
		t.Fatalf("carried token %q", got)
	}
	if _, set := os.LookupEnv(bridge.TokenFDEnv); set {
		t.Error("the descriptor's number is still in the environment")
	}

	r, w, _ = os.Pipe()
	_, _ = w.WriteString("not a token")
	w.Close()
	t.Setenv(bridge.TokenFDEnv, strconv.Itoa(int(r.Fd())))
	if got := carriedToken(); got != "" {
		t.Errorf("took %q from a descriptor that carried no token", got)
	}
}
