package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// maxResponseBytes caps a REST response body. A hundred messages at
// Discord's limits come to well under a megabyte.
const maxResponseBytes = 8 << 20

// APIError is a refusal from Discord's API, other than 401 and 429.
type APIError struct {
	Status  int    // HTTP status
	Code    int    // Discord's JSON error code, 0 when absent
	Message string // Discord's message, redacted and capped
	Route   string // the route template, never the path with its ids
}

func (e *APIError) Error() string {
	return fmt.Sprintf("discord: %s: HTTP %d, code %d: %s", e.Route, e.Status, e.Code, e.Message)
}

// IsNotFound reports whether err is Discord's 404.
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// IsForbidden reports whether err is Discord's 403 (a missing permission).
func IsForbidden(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusForbidden
}

// req is one REST call. route is the template ("GET /channels/{c}/messages"),
// major the ids Discord buckets by (channel, guild or webhook), path the
// real path under the API base.
type req struct {
	method, route, major, path string
	query                      url.Values
	body                       any
}

// do runs a call: rate limits, retries on 429, 5xx and network errors, and
// strict decoding of the answer into out (nil to discard it).
func (c *Client) do(ctx context.Context, r req, out any) error {
	if err := c.Stopped(); err != nil {
		return err
	}
	var payload []byte
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return fmt.Errorf("discord: %s: encode: %w", r.route, err)
		}
		payload = b
	}
	u := c.apiBase + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}
	attempt := 0
	for {
		attempt++
		status, body, err := c.once(ctx, r, u, payload)
		switch {
		case err != nil && ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, ErrTooManyInvalid), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return err
		case err != nil || status >= 500:
			// A network error or Discord's own failure: back off and retry.
			if attempt >= c.maxAttempts {
				if err != nil {
					return err
				}
				return &APIError{Status: status, Message: "Discord kept failing", Route: r.route}
			}
			if serr := sleep(ctx, c.backoff(attempt)); serr != nil {
				return serr
			}
			continue
		case status == http.StatusTooManyRequests:
			// once already recorded the wait; the next acquire waits it out.
			if attempt >= c.maxAttempts {
				return &APIError{Status: status, Message: "still rate limited", Route: r.route}
			}
			continue
		case status == http.StatusUnauthorized:
			c.stop(ErrUnauthorized)
			return ErrUnauthorized
		case status >= 400:
			return c.apiError(r.route, status, body)
		}
		if out == nil || status == http.StatusNoContent {
			return nil
		}
		if err := decodeStrict(body, out); err != nil {
			return fmt.Errorf("discord: %s: %w", r.route, err)
		}
		return nil
	}
}

// once makes one request. A 429's wait is recorded in the limiter here,
// while the bucket is held.
func (c *Client) once(ctx context.Context, r req, u string, payload []byte) (int, []byte, error) {
	b, err := c.limits.acquire(ctx, r.route, r.major)
	if err != nil {
		return 0, nil, err
	}
	defer b.release()
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	hr, err := http.NewRequestWithContext(ctx, r.method, u, rd)
	if err != nil {
		return 0, nil, fmt.Errorf("discord: %s: bad request", r.route)
	}
	hr.Header.Set("Authorization", c.tok.header())
	hr.Header.Set("User-Agent", userAgent)
	if payload != nil {
		hr.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(hr)
	if err != nil {
		// net/http's error names the URL; ours names the route only, so no
		// id, query or webhook token reaches a log through it.
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, fmt.Errorf("discord: %s: network error: %s", r.route, redactWith(rootCause(err), c.tok))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("discord: %s: reading the answer: %s", r.route, redactWith(rootCause(err), c.tok))
	}
	if len(body) > maxResponseBytes {
		return 0, nil, fmt.Errorf("discord: %s: the answer is larger than %d bytes", r.route, maxResponseBytes)
	}
	c.limits.update(r.route, r.major, b, resp.Header)
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		var rl struct {
			RetryAfter float64 `json:"retry_after"`
			Global     bool    `json:"global"`
		}
		_ = json.Unmarshal(body, &rl)
		if rl.RetryAfter <= 0 {
			if v, err := strconv.ParseFloat(hdr(resp.Header, "Retry-After"), 64); err == nil {
				rl.RetryAfter = v
			}
		}
		if !(rl.RetryAfter > 0) {
			// A 429 that names no wait (or a nonsense one) still waits: the
			// floor, so a broken or hostile answer cannot spin the client
			// through its attempts and into the invalid-request cap.
			rl.RetryAfter = c.rateFloor.Seconds()
		}
		global := rl.Global || hdr(resp.Header, "X-RateLimit-Global") == "true" || hdr(resp.Header, "X-RateLimit-Scope") == "global"
		shared := hdr(resp.Header, "X-RateLimit-Scope") == "shared"
		c.limits.limited(b, rl.RetryAfter, global, shared)
		c.log("discord: %s: rate limited for %.2fs (global %v)", r.route, rl.RetryAfter, global)
	case http.StatusUnauthorized, http.StatusForbidden:
		c.limits.noteInvalid()
	}
	return resp.StatusCode, body, nil
}

func (c *Client) apiError(route string, status int, body []byte) error {
	var e struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	return &APIError{Status: status, Code: e.Code, Message: clip(redactWith(e.Message, c.tok), 200), Route: route}
}

// backoff is the delay before try attempt+1: exponential from backoffMin to
// backoffMax, with full jitter over its upper half.
func (c *Client) backoff(attempt int) time.Duration {
	d := c.backoffMin
	for i := 1; i < attempt && d < c.backoffMax; i++ {
		d *= 2
	}
	d = min(d, c.backoffMax)
	return d/2 + rand.N(d/2+1)
}

// rootCause is the innermost error's text: no URL wrapping.
func rootCause(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err.Error()
		}
		err = u
	}
}

// decodeStrict decodes one JSON value into out, refusing trailing data and a
// top level of the wrong kind. Fields Discord adds later are ignored: the
// client would otherwise break on every API release. What is decoded is then
// checked by the type's own validate, when it has one.
func decodeStrict(body []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return errors.New("malformed answer")
	}
	if dec.More() {
		return errors.New("malformed answer: trailing data")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("malformed answer: trailing data")
	}
	if v, ok := out.(validator); ok {
		if err := v.validate(); err != nil {
			return err
		}
	}
	return nil
}

type validator interface{ validate() error }
