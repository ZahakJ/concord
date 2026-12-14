package bridge

import "testing"

// 29-U1 recheck. A device that joined Dev long ago keeps the floor of that
// day: the recorded floor is used alone, however far the dev builds have
// moved on since.
func TestReview29bRecordedFloorGoesStale(t *testing.T) {
	f, ok := backToStableFloor("v1.10.0-dev.3", "v1.4.0")
	if !ok {
		t.Fatal("no floor")
	}
	if !f.Less(semver{Major: 1, Minor: 9}) {
		t.Skip("fixed: the floor is the higher of the recorded one and the line below the dev build")
	}
	t.Logf("reproduced: a v1.10.0-dev.3 device that joined Dev at v1.4.0 may be taken back as far as v%d.%d.%d", f.Major, f.Minor, f.Patch)
}
