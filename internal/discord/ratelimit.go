package discord

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Discord's limits (4.6), kept with room to spare.
const (
	// globalPerSecond is under Discord's 50 requests a second per bot.
	globalPerSecond = 40
	// invalidWindow and invalidCap: Discord bans an IP for a while after
	// 10,000 invalid requests (401, 403, 429) in ten minutes. The client
	// stops well short.
	invalidWindow = 10 * time.Minute
	invalidCap    = 5000
	// maxWait bounds one wait the server asks for. A reset or retry_after
	// past it is treated as this long, so a hostile or broken header cannot
	// park the bridge for a year.
	maxWait = 10 * time.Minute
)

// ErrTooManyInvalid: the client made too many refused requests and stops
// before Discord bans the address.
var ErrTooManyInvalid = errors.New("discord: too many refused requests; stopping before Discord blocks this address")

// limiter holds the global limit and every route's bucket.
type limiter struct {
	mu          sync.Mutex
	tokens      float64
	last        time.Time
	globalUntil time.Time
	routeBucket map[string]string  // route key -> Discord's bucket hash
	buckets     map[string]*bucket // bucket hash (or route key) + major -> state
	invalid     []time.Time
}

// bucket is one rate-limit bucket. Its lock is held for the whole of a
// request, so requests in one bucket go one at a time and each sees the
// remaining count the last one left.
type bucket struct {
	lock      chan struct{} // a mutex a waiter can give up on
	mu        sync.Mutex
	known     bool
	remaining int
	reset     time.Time
}

func newLimiter() *limiter {
	return &limiter{tokens: globalPerSecond, last: time.Now(), routeBucket: map[string]string{}, buckets: map[string]*bucket{}}
}

func (l *limiter) bucketFor(route, major string) *bucket {
	l.mu.Lock()
	defer l.mu.Unlock()
	id := route
	if h, ok := l.routeBucket[route]; ok {
		id = h
	}
	key := id + "\x00" + major
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{lock: make(chan struct{}, 1)}
		l.buckets[key] = b
	}
	return b
}

// acquire waits for the global limit and for route's bucket, and returns the
// bucket locked. The caller releases it after reading the response headers.
func (l *limiter) acquire(ctx context.Context, route, major string) (*bucket, error) {
	b := l.bucketFor(route, major)
	select {
	case b.lock <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// The bucket: when it is spent, wait for its reset.
	b.mu.Lock()
	var wait time.Duration
	if b.known && b.remaining <= 0 {
		wait = time.Until(b.reset)
	}
	b.mu.Unlock()
	if err := sleep(ctx, wait); err != nil {
		b.release()
		return nil, err
	}
	if err := l.global(ctx); err != nil {
		b.release()
		return nil, err
	}
	return b, nil
}

func (b *bucket) release() { <-b.lock }

// global waits for a token from the global bucket and for any global 429.
func (l *limiter) global(ctx context.Context) error {
	for {
		l.mu.Lock()
		now := time.Now()
		if l.tooManyInvalidLocked(now) {
			l.mu.Unlock()
			return ErrTooManyInvalid
		}
		if now.Before(l.globalUntil) {
			d := l.globalUntil.Sub(now)
			l.mu.Unlock()
			if err := sleep(ctx, d); err != nil {
				return err
			}
			continue
		}
		l.tokens = math.Min(globalPerSecond, l.tokens+now.Sub(l.last).Seconds()*globalPerSecond)
		l.last = now
		if l.tokens >= 1 {
			l.tokens--
			l.mu.Unlock()
			return nil
		}
		d := time.Duration((1 - l.tokens) / globalPerSecond * float64(time.Second))
		l.mu.Unlock()
		if err := sleep(ctx, d); err != nil {
			return err
		}
	}
}

// update takes a response's rate-limit headers into route's bucket.
func (l *limiter) update(route, major string, b *bucket, h http.Header) {
	now := time.Now()
	if hash := hdr(h, "X-RateLimit-Bucket"); hash != "" && len(hash) <= 64 {
		l.mu.Lock()
		if l.routeBucket[route] != hash {
			l.routeBucket[route] = hash
			// The state moves to the bucket's own key; requests that already
			// hold the old one finish under it.
			l.buckets[hash+"\x00"+major] = b
		}
		l.mu.Unlock()
	}
	rem, err1 := strconv.Atoi(hdr(h, "X-RateLimit-Remaining"))
	after, err2 := strconv.ParseFloat(hdr(h, "X-RateLimit-Reset-After"), 64)
	if err1 != nil || err2 != nil {
		return
	}
	b.mu.Lock()
	b.known = true
	b.remaining = max(rem, 0)
	b.reset = now.Add(boundWait(after))
	b.mu.Unlock()
}

// limited records a 429. global blocks every request; otherwise the bucket
// is spent until retry_after has passed. A 429 of the "shared" scope is the
// resource's, not ours, and does not count as invalid.
func (l *limiter) limited(b *bucket, retryAfter float64, global, shared bool) {
	d := boundWait(retryAfter)
	now := time.Now()
	if global {
		l.mu.Lock()
		if t := now.Add(d); t.After(l.globalUntil) {
			l.globalUntil = t
		}
		l.mu.Unlock()
	} else {
		b.mu.Lock()
		b.known = true
		b.remaining = 0
		if t := now.Add(d); t.After(b.reset) {
			b.reset = t
		}
		b.mu.Unlock()
	}
	if !shared {
		l.noteInvalid()
	}
}

func (l *limiter) noteInvalid() {
	l.mu.Lock()
	l.invalid = append(l.invalid, time.Now())
	l.mu.Unlock()
}

func (l *limiter) tooManyInvalidLocked(now time.Time) bool {
	i := 0
	for i < len(l.invalid) && now.Sub(l.invalid[i]) > invalidWindow {
		i++
	}
	l.invalid = l.invalid[i:]
	return len(l.invalid) >= invalidCap
}

// boundWait turns seconds from a header into a wait in [0, maxWait]. NaN,
// negative and huge values are bounded.
func boundWait(secs float64) time.Duration {
	if !(secs > 0) {
		return 0
	}
	if secs > maxWait.Seconds() {
		return maxWait
	}
	return time.Duration(secs * float64(time.Second))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
