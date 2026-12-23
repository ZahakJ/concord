package pagenet

import (
	"os"
	"runtime"
	"sort"
	"testing"
	"time"
)

// TestMeasureSessionOpen measures, on the machine it runs on, the time
// from nothing to a session's first answer (a new key, the TCP and Noise
// session to the relay, the circuit, Noise inside it, one `heads`) and
// the memory one open session holds on the device. Everything is on
// loopback, so it is the device's own cost, not the network's. Run with
// CONCORD_PAGENET_MEASURE=1 and without -race.
func TestMeasureSessionOpen(t *testing.T) {
	if os.Getenv("CONCORD_PAGENET_MEASURE") != "1" {
		t.Skip("CONCORD_PAGENET_MEASURE=1 to measure")
	}
	w := newWorld(t)
	w.d.trace = nil
	const n = 40
	var ds []time.Duration
	for i := 0; i < n; i++ {
		start := time.Now()
		rd, err := w.d.SocialScreenOpened(tctx(t))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rd.Heads(tctx(t), "all", 1<<20); err != nil {
			t.Fatal(err)
		}
		ds = append(ds, time.Since(start))
		rd.Close()
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	t.Logf("this PC: session open to first answer, %d sessions: median %s, p90 %s, max %s", n, ds[n/2], ds[n*9/10], ds[n-1])

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var open []*ReadSession
	const m = 8 // 3a's figure; slice 3b's relay takes 64 (TestMeasureRelay)
	for i := 0; i < m; i++ {
		rd, err := w.d.SocialScreenOpened(tctx(t))
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, rd)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("this PC: heap in use per open session (device, relay and store sides together, so an upper bound for the device): %.0f KiB",
		float64(int64(after.HeapInuse)-int64(before.HeapInuse))/m/1024)
	for _, rd := range open {
		rd.Close()
	}
}
