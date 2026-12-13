//go:build !e2ehooks

package bridge

import "testing"

// A default build, which is what every release is, has none of the e2e test
// methods: no way to send a forged origin or to publish a persona as a test
// asks. The release target also refuses a binary that names them (Makefile).
func TestNoE2EHooksInADefaultBuild(t *testing.T) {
	if e2eDispatch != nil {
		t.Fatal("e2eDispatch is set in a build without the e2ehooks tag")
	}
	for _, name := range []string{"E2ESendMirrored", "E2EForgeMirrored", "E2EPublishPersona"} {
		if _, err := (&Bridge{}).Dispatch(name, nil); err == nil {
			t.Fatalf("%s is answered in a default build", name)
		}
	}
}
