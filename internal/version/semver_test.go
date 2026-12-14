package version

import "testing"

// One ordering for the updater and both installers (review 29, U2): a dev
// build sorts below its own release and above the release before it, and
// anything that is neither form is never "less" than anything.
func TestLessOrdersDevVersions(t *testing.T) {
	order := []string{"v1.0.0", "v1.2.0-dev.1", "v1.2.0-dev.2", "v1.2.0-dev.10", "v1.2.0", "v1.3.0-dev.2", "v1.3.0", "v1.10.0"}
	for i := range order {
		for j := range order {
			if got := Less(order[i], order[j]); got != (i < j) {
				t.Errorf("Less(%s, %s) = %v, want %v", order[i], order[j], got, i < j)
			}
		}
	}
	// The installer's two cases from the review: both are older than what is
	// installed, so the copy being run must hand over, not overwrite.
	if !Less("v1.0.0", "v1.3.0-dev.2") || !Less("v1.2.0-dev.1", "v1.3.0") {
		t.Fatal("the installer guard does not order dev versions")
	}
	for _, bad := range []string{"dev", "", "v1.2", "v1.2.3.4", "v1.2.3-rc1", "v1.2.3-dev", "v1.2.3-dev.0", "v1.2.3-dev.+1", "v1.2.3-DEV.1", "v1.2.3+dev.1", "v1.2.3-dev.1-dev.2", "v1.2.3-dev.1234567890", "vv1.2.3"} {
		if _, ok := Parse(bad); ok {
			t.Errorf("Parse(%q) accepted", bad)
		}
		if Less(bad, "v9.9.9") || Less("v0.0.1", bad) {
			t.Errorf("%q compared as a version", bad)
		}
	}
	if v, ok := Parse("1.2.3"); !ok || v.Dev != 0 || v.Minor != 2 {
		t.Fatalf("Parse without the v: %+v %v", v, ok)
	}
	if v, ok := Parse("v1.2.3-dev.4"); !ok || !v.IsDev() || v.Dev != 4 {
		t.Fatalf("Parse dev: %+v %v", v, ok)
	}
}
