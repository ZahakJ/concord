package net

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// A file request is answered by any number of frames, each read whole and
// handed over in order; an empty frame is an answer too.
func TestFileRequestFrames(t *testing.T) {
	a, b := pairOn(t, "/ip4/127.0.0.1/tcp/0")
	big := bytes.Repeat([]byte{7}, 1<<20+16)
	a.HandleFiles(func(_ context.Context, from peer.ID, req []byte, send func([]byte) error) {
		if from != b.PeerID() {
			t.Errorf("request from %s", from)
		}
		for _, f := range [][]byte{req, {}, big, []byte("end")} {
			if send(f) != nil {
				return
			}
		}
	})
	var got [][]byte
	err := b.RequestFile(context.Background(), a.PeerID(), []byte(`{"q":1}`), func(f []byte) error {
		got = append(got, bytes.Clone(f))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || string(got[0]) != `{"q":1}` || len(got[1]) != 0 || !bytes.Equal(got[2], big) || string(got[3]) != "end" {
		t.Fatalf("frames: %d", len(got))
	}
	// The requester stops when its callback says so.
	stop := errors.New("enough")
	n := 0
	err = b.RequestFile(context.Background(), a.PeerID(), []byte("x"), func([]byte) error {
		n++
		return stop
	})
	if !errors.Is(err, stop) || n != 1 {
		t.Fatalf("stop: %v after %d", err, n)
	}
	// An oversized request is not answered.
	err = b.RequestFile(context.Background(), a.PeerID(), make([]byte, maxFileRequest+1), func([]byte) error { return nil })
	if err == nil {
		t.Fatal("an oversized request went through")
	}
}

// Cancelling the requester's context ends a transfer at once, mid-frame.
func TestFileRequestCancel(t *testing.T) {
	a, b := pairOn(t, "/ip4/127.0.0.1/tcp/0")
	chunk := make([]byte, 1<<20)
	a.HandleFiles(func(_ context.Context, _ peer.ID, _ []byte, send func([]byte) error) {
		for send(chunk) == nil {
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	frames := 0
	start := time.Now()
	err := b.RequestFile(ctx, a.PeerID(), []byte("x"), func([]byte) error {
		if frames++; frames == 3 {
			cancel()
		}
		return nil
	})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}
}

// Throughput of the file framing against a raw stream between the same two
// hosts, over TCP and over QUIC on loopback. Logged, and run only with
// CONCORD_FILE_BENCH=1 (heavy lane): it moves 100 MiB per case.
func TestFileThroughputAgainstRawStream(t *testing.T) {
	if os.Getenv("CONCORD_FILE_BENCH") != "1" {
		t.Skip("set CONCORD_FILE_BENCH=1")
	}
	const total = 100 << 20
	const chunkLen = 1<<20 + 16
	for _, addr := range []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"} {
		a, b := pairOn(t, addr)
		// Raw: one stream, bytes as fast as they go.
		a.h.SetStreamHandler("/concord/rawbench/1", func(s network.Stream) {
			buf := make([]byte, 1<<20)
			for sent := 0; sent < total; sent += len(buf) {
				if _, err := s.Write(buf); err != nil {
					return
				}
			}
			s.Close()
		})
		start := time.Now()
		s, err := b.h.NewStream(context.Background(), a.PeerID(), "/concord/rawbench/1")
		if err != nil {
			t.Fatal(err)
		}
		n, _ := io.Copy(io.Discard, s)
		raw := time.Since(start)
		if n != total {
			t.Fatalf("raw moved %d", n)
		}
		// File framing: four streams, 25 requests of 4 MiB... 100 chunks in all.
		chunk := make([]byte, chunkLen)
		a.HandleFiles(func(_ context.Context, _ peer.ID, _ []byte, send func([]byte) error) {
			for i := 0; i < 4; i++ {
				if send(chunk) != nil {
					return
				}
			}
		})
		start = time.Now()
		var wg sync.WaitGroup
		var mu sync.Mutex
		moved := 0
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for r := 0; r < 25/4+1; r++ {
					_ = b.RequestFile(context.Background(), a.PeerID(), []byte("x"), func(f []byte) error {
						mu.Lock()
						moved += len(f)
						mu.Unlock()
						return nil
					})
				}
			}()
		}
		wg.Wait()
		framed := time.Since(start)
		mbps := func(n int, d time.Duration) string { return fmt.Sprintf("%.0f MB/s", float64(n)/d.Seconds()/1e6) }
		t.Logf("%s: raw stream %v (%s); file framing, 4 streams %v (%s)", addr, raw.Round(time.Millisecond), mbps(total, raw),
			framed.Round(time.Millisecond), mbps(moved, framed))
	}
}
