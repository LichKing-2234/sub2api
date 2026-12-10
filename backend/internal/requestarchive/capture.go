package requestarchive

import (
	"io"
	"net/http"
	"strings"
	"time"
)

// Capture keeps a copy of a request body while the gateway reads it, so the
// archive sees the bytes exactly as the client sent them (still compressed if
// the client compressed them; the archive service decodes).
type Capture struct {
	tap      *Tap
	src      io.ReadCloser
	length   int64 // announced Content-Length, -1 if unknown
	buf      []byte
	reserved int64
	skipped  string // why the body will not be kept ("" = keeping it)
	eof      bool
}

// CaptureBody wraps a request body; nil means "leave the body alone" (tap off,
// paused, or the budget cannot hold the announced length).
func (t *Tap) CaptureBody(body io.ReadCloser, contentLength int64) *Capture {
	if !t.Active() || body == nil || body == http.NoBody {
		return nil
	}
	c := &Capture{tap: t, src: body, length: contentLength}
	switch {
	case contentLength > t.maxBody:
		c.skipped = "too_large"
	case contentLength > 0:
		if !t.reserve(contentLength) {
			t.droppedBudget.Add(1)
			return nil
		}
		c.reserved = contentLength
		c.buf = make([]byte, 0, contentLength)
	}
	return c
}

func (c *Capture) Read(p []byte) (int, error) {
	n, err := c.src.Read(p)
	if n > 0 && c.skipped == "" {
		c.keep(p[:n])
	}
	if err == io.EOF {
		c.eof = true
	}
	return n, err
}

func (c *Capture) Close() error { return c.src.Close() }

func (c *Capture) keep(p []byte) {
	need := int64(len(c.buf) + len(p))
	if need > c.tap.maxBody {
		c.skip("too_large")
		return
	}
	if need > c.reserved {
		grow := need - c.reserved
		if grow < 1<<20 {
			grow = 1 << 20
		}
		if !c.tap.reserve(grow) {
			c.tap.droppedBudget.Add(1)
			c.skip("budget")
			return
		}
		c.reserved += grow
	}
	c.buf = append(c.buf, p...)
}

func (c *Capture) skip(reason string) {
	c.skipped = reason
	c.buf = nil
	c.tap.release(c.reserved)
	c.reserved = 0
}

// Discard drops the captured bytes (the request is not archived).
func (c *Capture) Discard() {
	if c != nil {
		c.buf = nil
		c.tap.release(c.reserved)
		c.reserved = 0
	}
}

// Submit sends the captured body with meta. A body the gateway did not read to
// the end is sent as metadata only.
func (c *Capture) Submit(meta Meta) {
	if c == nil {
		return
	}
	complete := c.eof || (c.length >= 0 && int64(len(c.buf)) == c.length)
	switch {
	case c.skipped != "":
		meta.BodyOmitted = c.skipped
		if c.length > 0 {
			meta.BodyBytes = int(c.length)
		}
		c.Discard()
		c.tap.submit(meta, nil, 0)
	case !complete:
		meta.BodyOmitted, meta.BodyBytes = "not_read", len(c.buf)
		c.Discard()
		c.tap.submit(meta, nil, 0)
	default:
		meta.BodyBytes = len(c.buf)
		body, reserved := c.buf, c.reserved
		c.buf, c.reserved = nil, 0
		c.tap.submit(meta, body, reserved)
	}
}

// credentialHeaders never leave the gateway; the archive only learns that they were present.
var credentialHeaders = map[string]bool{
	"authorization": true, "proxy-authorization": true, "cookie": true, "set-cookie": true,
	"x-api-key": true, "api-key": true, "x-goog-api-key": true, "anthropic-api-key": true,
	"openai-api-key": true, "x-amz-security-token": true,
}

// SafeHeaders copies request headers with credential values replaced.
func SafeHeaders(h http.Header) map[string][]string {
	out := make(map[string][]string, len(h))
	for name, values := range h {
		lower := strings.ToLower(name)
		if credentialHeaders[lower] || strings.Contains(lower, "token") || strings.Contains(lower, "secret") ||
			strings.Contains(lower, "password") || strings.Contains(lower, "api-key") || strings.Contains(lower, "apikey") {
			masked := make([]string, len(values))
			for i := range masked {
				masked[i] = "[REDACTED]"
			}
			out[name] = masked
			continue
		}
		out[name] = append([]string(nil), values...)
	}
	return out
}

// Now is the record timestamp source (overridable in tests).
var Now = time.Now
