package app

import (
	"os"
	"testing"
)

// TestMain answers yes on every issuer's link prompt, standing in for the
// person at the issuer in the many tests that link a device to get on with
// something else. Tests about the prompt itself opt their issuer out with
// manualLinkConfirm.
//
// It also keeps every test node on loopback: a Service or link host whose
// test names no listen addresses would otherwise bind 0.0.0.0 and ::.
func TestMain(m *testing.M) {
	testLinkAutoConfirm = true
	testListenAddrs = []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"}
	os.Exit(m.Run())
}
