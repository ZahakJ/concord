package main

import "testing"

// Review 29: a dev asset signed under a v-stamped name ("-v1.2.0-dev.3") would
// read as v1.2.0 to every build from before the dev channel, and a signature
// never expires. So the signing step itself refuses such a manifest, whatever
// produced it.
func TestSignRefusesVStampedDevNames(t *testing.T) {
	for _, sums := range []string{
		"aa  concord-linux-amd64-v1.2.0-dev.3\n",
		"aa  concord-linux-amd64-1.2.0-dev.3\nbb  concord-desktop-windows-v1.2.0-dev.3.exe\n",
		"aa  Concord-Setup-v0.70.0-dev.1.exe\n",
	} {
		if err := checkManifest([]byte(sums)); err == nil {
			t.Errorf("signed a manifest naming a v-stamped dev asset:\n%s", sums)
		}
	}
	for _, sums := range []string{
		"aa  concord-linux-amd64-v1.2.0\nbb  WINDOWS.md\n",
		"aa  concord-linux-amd64-1.2.0-dev.3\nbb  concord-1.2.0-dev.3-android.apk\n",
	} {
		if err := checkManifest([]byte(sums)); err != nil {
			t.Errorf("refused a good manifest: %v\n%s", err, sums)
		}
	}
}
