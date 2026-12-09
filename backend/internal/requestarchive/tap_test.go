//go:build unit

package requestarchive

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeArchive is a stand-in for the sub2api-request-archive service.
type fakeArchive struct {
	mu       sync.Mutex
	metas    []Meta
	bodies   [][]byte
	disabled bool
	status   int
	srv      *httptest.Server
}

func newFakeArchive(t *testing.T) *fakeArchive {
	f := &fakeArchive{status: http.StatusAccepted}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.disabled {
			w.Header().Set("X-Archive-Enabled", "false")
			w.WriteHeader(http.StatusOK)
			return
		}
		nl := bytes.IndexByte(raw, '\n')
		var meta Meta
		require.NoError(t, json.Unmarshal(raw[:nl], &meta))
		f.metas = append(f.metas, meta)
		f.bodies = append(f.bodies, raw[nl+1:])
		w.Header().Set("X-Archive-Enabled", "true")
		w.WriteHeader(f.status)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeArchive) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.metas)
}

func newTestTap(t *testing.T, url string, extra map[string]string) *Tap {
	env := map[string]string{"GATEWAY_REQUEST_ARCHIVE_URL": url, "GATEWAY_REQUEST_ARCHIVE_SENDERS": "1"}
	for k, v := range extra {
		env[k] = v
	}
	tap := NewFromEnv(func(k string) string { return env[k] }, nil)
	require.NotNil(t, tap)
	return tap
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readAll(t *testing.T, c *Capture) {
	_, err := io.ReadAll(c)
	require.NoError(t, err)
}

func TestTapOffWithoutURL(t *testing.T) {
	require.Nil(t, NewFromEnv(func(string) string { return "" }, nil))
	var tap *Tap
	require.False(t, tap.Active())
	require.Nil(t, tap.CaptureBody(io.NopCloser(strings.NewReader("x")), 1))
}

func TestCaptureSendsBodyAndReleasesBudget(t *testing.T) {
	archive := newFakeArchive(t)
	tap := newTestTap(t, archive.srv.URL, nil)
	body := `{"model":"gpt-5","input":"hi"}`
	c := tap.CaptureBody(io.NopCloser(strings.NewReader(body)), int64(len(body)))
	require.NotNil(t, c)
	readAll(t, c)
	c.Submit(Meta{Time: time.Now(), Transport: "http", Method: "POST", Path: "/v1/responses", UserID: 7})

	waitFor(t, func() bool { return archive.count() == 1 })
	require.Equal(t, body, string(archive.bodies[0]))
	require.Equal(t, len(body), archive.metas[0].BodyBytes)
	require.EqualValues(t, 7, archive.metas[0].UserID)
	require.NotEmpty(t, archive.metas[0].GatewayHost)
	waitFor(t, func() bool { return tap.budget.Load() == 0 })
	require.EqualValues(t, 1, tap.sent.Load())
}

func TestCaptureBodyLimitsAndUnreadBodies(t *testing.T) {
	archive := newFakeArchive(t)
	tap := newTestTap(t, archive.srv.URL, map[string]string{"GATEWAY_REQUEST_ARCHIVE_MAX_BODY_BYTES": "8"})

	big := tap.CaptureBody(io.NopCloser(strings.NewReader("0123456789")), 10)
	readAll(t, big)
	big.Submit(Meta{Time: time.Now(), Method: "POST", Path: "/big"})

	partial := tap.CaptureBody(io.NopCloser(strings.NewReader("abcdef")), 6)
	buf := make([]byte, 3)
	_, _ = partial.Read(buf)
	partial.Submit(Meta{Time: time.Now(), Method: "POST", Path: "/partial"})

	waitFor(t, func() bool { return archive.count() == 2 })
	byPath := map[string]Meta{}
	for i, m := range archive.metas {
		byPath[m.Path] = m
		require.Empty(t, archive.bodies[i], "metadata only")
	}
	require.Equal(t, "too_large", byPath["/big"].BodyOmitted)
	require.Equal(t, 10, byPath["/big"].BodyBytes)
	require.Equal(t, "not_read", byPath["/partial"].BodyOmitted)
	waitFor(t, func() bool { return tap.budget.Load() == 0 })

	tap.budget.Store(tap.maxBudget)
	require.Nil(t, tap.CaptureBody(io.NopCloser(strings.NewReader("abc")), 3), "no budget: leave the body alone")
	require.EqualValues(t, 1, tap.droppedBudget.Load())
}

func TestTapPausesWhenArchiveIsDisabledOrDown(t *testing.T) {
	archive := newFakeArchive(t)
	archive.disabled = true
	tap := newTestTap(t, archive.srv.URL, nil)
	tap.SubmitFrame(Meta{Time: time.Now(), Method: "GET", Path: "/v1/responses", Transport: "ws", WSTurn: 1}, []byte(`{"type":"response.create"}`))
	waitFor(t, func() bool { return !tap.Active() })
	require.EqualValues(t, 1, tap.disabledHits.Load())

	down := newTestTap(t, "http://127.0.0.1:1", nil)
	for i := 0; i < failuresBeforeOff; i++ {
		down.SubmitFrame(Meta{Time: time.Now(), Method: "GET", Path: "/x"}, []byte("{}"))
	}
	waitFor(t, func() bool { return !down.Active() })
	require.EqualValues(t, failuresBeforeOff, down.droppedSend.Load())
}

func TestSafeHeadersMasksCredentials(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer sk-abc")
	h.Set("X-Api-Key", "k")
	h.Set("X-Session-Token", "t")
	h.Set("User-Agent", "codex_cli_rs/0.170.0")
	got := SafeHeaders(h)
	require.Equal(t, []string{"[REDACTED]"}, got["Authorization"])
	require.Equal(t, []string{"[REDACTED]"}, got["X-Api-Key"])
	require.Equal(t, []string{"[REDACTED]"}, got["X-Session-Token"])
	require.Equal(t, []string{"codex_cli_rs/0.170.0"}, got["User-Agent"])
}
