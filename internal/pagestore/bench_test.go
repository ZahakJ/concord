package pagestore

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
)

// TestMeasureStore measures requests a second and memory for an in-process
// store over 127.0.0.1. It runs only with CONCORD_STORE_BENCH=1, without
// -race:
//
//	CONCORD_STORE_BENCH=1 go test -run TestMeasureStore -v ./internal/pagestore
//
// The numbers are this machine's, not the target's.
func TestMeasureStore(t *testing.T) {
	if os.Getenv("CONCORD_STORE_BENCH") != "1" {
		t.Skip("CONCORD_STORE_BENCH=1 to measure")
	}
	// The store runs alone in a child process (this test binary, re-run as
	// the node), so its memory is the store's and not the clients'.
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMeasureStoreChild$")
	cmd.Env = append(os.Environ(), "CONCORD_STORE_BENCH_CHILD="+dir)
	cmd.Stderr = os.Stderr
	outp, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Signal(os.Interrupt); cmd.Wait() })
	sc := bufio.NewScanner(outp)
	var addr string
	for sc.Scan() {
		if a, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "Listening: "); ok {
			addr = a
			break
		}
	}
	go io.Copy(io.Discard, outp)
	info, err := peer.AddrInfoFromString(addr)
	if err != nil {
		t.Fatalf("child said %q: %v", addr, err)
	}
	opCfg := Config{Dir: dir, MaxDisk: 2000 * AllocBytes, DailyBytes: 30e9}
	op, err := open(opCfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Close()
	n := &node{t: t, st: op}
	mk := func() *Client {
		priv, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
		h, err := NewHost(priv, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		h.Peerstore().AddAddrs(info.ID, info.Addrs, peerstore.PermanentAddrTTL)
		return &Client{H: h, Node: info.ID}
	}
	c := mk()
	childMem := func() string {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", cmd.Process.Pid))
		var rss, hwm string
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "VmRSS:"); ok {
				rss = strings.TrimSpace(v)
			}
			if v, ok := strings.CutPrefix(l, "VmHWM:"); ok {
				hwm = strings.TrimSpace(v)
			}
		}
		return "RSS " + rss + ", peak " + hwm
	}
	t.Logf("store process at start: %s", childMem())
	const pagesN = 200
	owners := make([]*owner, pagesN)
	pics := make([][]byte, pagesN)
	start := time.Now()
	for i := range owners {
		o := newOwner(t, []byte(info.ID))
		setup(t, n, c, o)
		owners[i] = o
	}
	setupDur := time.Since(start)
	start = time.Now()
	for i, o := range owners {
		if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
			t.Fatal(err)
		}
		pics[i] = blob(t, 64<<10)
		if err := c.Put(ctx(t), o.W, pics[i], 10); err != nil {
			t.Fatal(err)
		}
	}
	putDur := time.Since(start)
	report := func(what string, reqs int64, d time.Duration, bytes int64) {
		t.Logf("%-34s %7d requests in %6.2fs: %8.0f req/s, %6.1f MB/s", what, reqs, d.Seconds(), float64(reqs)/d.Seconds(), float64(bytes)/d.Seconds()/1e6)
	}
	report("open+slot (serial, one session)", pagesN*3, setupDur, 0)
	report("put head 4 KiB + 64 KiB (serial)", pagesN*2, putDur, pagesN*(4<<10+64<<10))

	for _, conc := range []int{1, 16, 64} {
		for _, kind := range []string{"get head 4 KiB", "get picture 64 KiB"} {
			readers := make([]*Client, conc)
			for i := range readers {
				readers[i] = mk()
			}
			var reqs, bytes atomic.Int64
			var wg sync.WaitGroup
			stop := time.Now().Add(3 * time.Second)
			start := time.Now()
			for i, r := range readers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for k := i; time.Now().Before(stop); k++ {
						o := owners[k%pagesN]
						name := HeadName
						if strings.HasPrefix(kind, "get picture") {
							name = ObjectName(pics[k%pagesN])
						}
						b, err := r.Get(ctx(t), o.slot(), name, 1<<20)
						if err != nil {
							t.Error(err)
							return
						}
						reqs.Add(1)
						bytes.Add(int64(len(b)))
					}
				}()
			}
			wg.Wait()
			report(fmt.Sprintf("%s, %d sessions", kind, conc), reqs.Load(), time.Since(start), bytes.Load())
		}
	}
	t.Logf("store process after the run: %s", childMem())
}

// TestMeasureStoreChild is the store process of TestMeasureStore.
func TestMeasureStoreChild(t *testing.T) {
	dir := os.Getenv("CONCORD_STORE_BENCH_CHILD")
	if dir == "" {
		t.Skip("the child of TestMeasureStore")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	cfg := Config{Dir: dir, MaxDisk: 2000 * AllocBytes, DailyBytes: 30e9}
	if err := runNode(ctx, cfg, []string{testListen}, os.Stdout); err != nil {
		t.Fatal(err)
	}
}
