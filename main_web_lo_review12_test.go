//go:build !wails && unix

package main

import "testing"

func TestLoRvLaunchURL(t *testing.T) {
	l, _ := newLabel()
	code := "0123456789abcdef0123456789abcdef"
	ok := []string{"http://" + l + ".localhost:8787/?c=" + code, "http://127.0.0.1:8787/?c=" + code}
	bad := []string{
		"https://" + l + ".localhost:8787/?c=" + code,
		"http://evil.example:80/?c=" + code,
		"http://evil.example/x/?c=" + code,
		"http://" + l + ".localhost:8787@evil.example/?c=" + code,
		"http://evil.example#" + l + ".localhost:8787/?c=" + code,
		"http://x@" + l + ".localhost:8787/?c=" + code,
		"http://" + l + ".localhost.evil.example:8787/?c=" + code,
		"http://" + l + ".localhost:8787/x/?c=" + code,
		"http://" + l + ".localhost:08787/?c=" + code,
		"http://" + l + ".localhost:8787/?c=" + code + "&x=1",
		"http://" + l + ".LOCALHOST:8787/?c=" + code,
		"http://a.localhost:8787/?c=" + code,
		"http://192.168.1.5:8787/?c=" + code,
	}
	for _, u := range ok {
		if !launchURLOK(u, "127.0.0.1:8787") {
			t.Errorf("refused %s", u)
		}
	}
	for _, u := range bad {
		if launchURLOK(u, "127.0.0.1:8787") {
			t.Errorf("accepted %s", u)
		}
	}
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		x, _ := newLabel()
		if !validLabel(x) || seen[x] {
			t.Fatalf("label %q", x)
		}
		seen[x] = true
	}
}
