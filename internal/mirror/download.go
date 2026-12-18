package mirror

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The download of a remote file (docs/DISCORD-BRIDGE.md 6.2). Its own HTTP
// client, which carries no credential of any kind, goes only to the hosts
// it is given, over HTTPS, and follows a redirect only to another of them.
// The size cap holds on the bytes as they arrive, whatever length was
// announced, and a download that makes no progress for the stall time is
// abandoned.

var (
	// ErrHostRefused: the URL, or a redirect, names a host off the list.
	ErrHostRefused = errors.New("mirror: that file is not on the network's file hosts")
	// ErrTooLarge: the file is over the cap.
	ErrTooLarge = errors.New("mirror: the file is over the limit")
	// ErrStalled: the download made no progress for the stall time.
	ErrStalled = errors.New("mirror: the download stalled")
)

// Downloader fetches remote files.
type Downloader struct {
	hosts  map[string]bool
	client *http.Client
	stall  time.Duration
	// The whole download's deadline is base plus the cap at floor bytes a
	// second: a host trickling a byte at a time inside the stall time is
	// cut off all the same (review 22).
	base    time.Duration
	floor   int64
	anyPort bool // tests: the fake's port; a file host's is 443
}

// NewDownloader is a downloader for exactly these host names.
func NewDownloader(hosts []string) *Downloader {
	d := &Downloader{hosts: map[string]bool{}, stall: 30 * time.Second, base: 2 * time.Minute, floor: 64 << 10}
	for _, h := range hosts {
		d.hosts[strings.ToLower(h)] = true
	}
	tr := &http.Transport{
		Proxy:                 nil,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConnsPerHost:   2,
		ForceAttemptHTTP2:     true,
	}
	d.client = &http.Client{
		Transport: tr,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("%w: too many redirects", ErrHostRefused)
			}
			return d.check(r.URL)
		},
	}
	return d
}

// check holds a URL to the list: https, a listed host, port 443, no
// credentials in it.
func (d *Downloader) check(u *url.URL) error {
	if u == nil || u.Scheme != "https" || u.User != nil || !d.hosts[strings.ToLower(u.Hostname())] {
		return ErrHostRefused
	}
	if p := u.Port(); p != "" && p != "443" && !d.anyPort {
		return ErrHostRefused
	}
	return nil
}

// Get writes the file at raw to w, at most max bytes, and returns how many
// it wrote.
func (d *Downloader) Get(ctx context.Context, raw string, w io.Writer, max int64) (int64, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return 0, ErrHostRefused
	}
	if err := d.check(u); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	slow := make(chan struct{})
	stalled := make(chan struct{})
	deadline := d.base + time.Duration(max/d.floor)*time.Second
	dctx, dcancel := context.WithTimeout(ctx, deadline)
	defer dcancel()
	go func() {
		<-dctx.Done()
		if errors.Is(dctx.Err(), context.DeadlineExceeded) {
			select {
			case <-stalled:
			default:
				close(slow)
			}
			cancel()
		}
	}()
	// The stall watch: reset by every read that brings bytes.
	progress := make(chan struct{}, 1)
	go func() {
		t := time.NewTimer(d.stall)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-progress:
				t.Reset(d.stall) // Go 1.23 timers: no drain needed
			case <-t.C:
				close(stalled)
				cancel()
				return
			}
		}
	}()
	isStall := func(err error) error {
		select {
		case <-stalled:
			return ErrStalled
		case <-slow:
			return ErrStalled
		default:
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "concord-bridge")
	resp, err := d.client.Do(req)
	if err != nil {
		if errors.Is(err, ErrHostRefused) {
			return 0, ErrHostRefused
		}
		return 0, isStall(fmt.Errorf("mirror: download: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("mirror: download: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > max {
		return 0, ErrTooLarge
	}
	var n int64
	buf := make([]byte, 32<<10)
	for {
		k, rerr := resp.Body.Read(buf)
		if k > 0 {
			select {
			case progress <- struct{}{}:
			default:
			}
			if n+int64(k) > max {
				return n, ErrTooLarge
			}
			if _, werr := w.Write(buf[:k]); werr != nil {
				return n, werr
			}
			n += int64(k)
		}
		if rerr == io.EOF {
			// The stall watch cancels the request, and an end can still be
			// read after that: the server, seeing the connection go, finished
			// its response. What arrived is not the whole file.
			if err := isStall(nil); err != nil {
				return n, err
			}
			return n, nil
		}
		if rerr != nil {
			return n, isStall(fmt.Errorf("mirror: download: %w", rerr))
		}
	}
}
