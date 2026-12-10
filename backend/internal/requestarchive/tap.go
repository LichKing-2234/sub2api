// Package requestarchive (fork-only, LichKing-2234/sub2api) is the gateway side of
// the request archive: it copies each gateway request body while the gateway
// reads it and sends the copy, with a small metadata line, to the separate
// sub2api-request-archive service (helm repository), which redacts, batches and
// uploads to S3. Nothing here touches the request path beyond one body copy:
// sends are asynchronous, memory is bounded, and failures only drop records.
//
// The tap is off unless GATEWAY_REQUEST_ARCHIVE_URL is set. The on/off switch
// lives in the archive service: when it answers "disabled" the tap pauses.
package requestarchive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

const (
	recordContentType = "application/x-sub2api-archive-record"
	defaultBudget     = 256 << 20
	defaultMaxBody    = 64 << 20
	defaultSenders    = 4
	queueLen          = 2048
	sendTimeout       = 30 * time.Second
	pauseWhenDisabled = time.Minute
	pauseWhenDown     = 30 * time.Second
	failuresBeforeOff = 3
	statusInterval    = 5 * time.Minute
)

// Meta is the metadata line sent in front of each body. It matches the
// archive service's Meta; credential headers are already removed.
type Meta struct {
	Time            time.Time           `json:"ts"`
	Transport       string              `json:"transport"` // http | ws
	WSTurn          int                 `json:"ws_turn,omitempty"`
	GatewayHost     string              `json:"gateway_host,omitempty"`
	ClientRequestID string              `json:"client_request_id,omitempty"`
	RequestID       string              `json:"request_id,omitempty"`
	Method          string              `json:"method"`
	Path            string              `json:"path"`
	Route           string              `json:"route,omitempty"`
	Query           string              `json:"query,omitempty"`
	Status          int                 `json:"status,omitempty"`
	DurationMs      int64               `json:"duration_ms,omitempty"`
	UserID          int64               `json:"user_id,omitempty"`
	APIKeyID        int64               `json:"api_key_id,omitempty"`
	GroupID         *int64              `json:"group_id,omitempty"`
	Platform        string              `json:"platform,omitempty"`
	ClientIP        string              `json:"client_ip,omitempty"`
	CodexClient     bool                `json:"codex_client"`
	Headers         map[string][]string `json:"headers,omitempty"`
	BodyBytes       int                 `json:"body_bytes"`
	BodyOmitted     string              `json:"body_omitted,omitempty"`
}

type record struct {
	meta     Meta
	body     []byte
	reserved int64
}

// Tap sends request copies to the archive service. A nil *Tap is a valid, inert tap.
type Tap struct {
	endpoint  string
	token     string
	host      string
	client    *http.Client
	maxBudget int64
	maxBody   int64

	budget      atomic.Int64
	pausedUntil atomic.Int64 // unix nanoseconds
	failures    atomic.Int32
	queue       chan *record

	sent          atomic.Int64
	droppedBudget atomic.Int64
	droppedQueue  atomic.Int64
	droppedSend   atomic.Int64
	droppedRemote atomic.Int64
	disabledHits  atomic.Int64
	lastLog       atomic.Int64
	lastWarn      atomic.Int64
}

var (
	defaultOnce sync.Once
	defaultTap  *Tap
)

// Default returns the process-wide tap built from the environment (nil when off).
func Default() *Tap {
	defaultOnce.Do(func() { defaultTap = NewFromEnv(os.Getenv, nil) })
	return defaultTap
}

// NewFromEnv builds and starts a tap, or returns nil when GATEWAY_REQUEST_ARCHIVE_URL is unset.
func NewFromEnv(getenv func(string) string, client *http.Client) *Tap {
	endpoint := strings.TrimRight(strings.TrimSpace(getenv("GATEWAY_REQUEST_ARCHIVE_URL")), "/")
	if endpoint == "" {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: sendTimeout, Transport: &http.Transport{
			Proxy:               nil, // in-cluster service: never through an egress proxy
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
		}}
	}
	host, _ := os.Hostname()
	t := &Tap{
		endpoint:  endpoint + "/v1/records",
		token:     strings.TrimSpace(getenv("GATEWAY_REQUEST_ARCHIVE_TOKEN")),
		host:      host,
		client:    client,
		maxBudget: envInt64(getenv, "GATEWAY_REQUEST_ARCHIVE_BUDGET_BYTES", defaultBudget),
		maxBody:   envInt64(getenv, "GATEWAY_REQUEST_ARCHIVE_MAX_BODY_BYTES", defaultMaxBody),
		queue:     make(chan *record, queueLen),
	}
	senders := int(envInt64(getenv, "GATEWAY_REQUEST_ARCHIVE_SENDERS", defaultSenders))
	for i := 0; i < senders; i++ {
		go t.sendLoop()
	}
	logger.L().Info("request_archive.tap_enabled", zap.String("endpoint", endpoint),
		zap.Int64("budget_bytes", t.maxBudget), zap.Int("senders", senders))
	return t
}

func envInt64(getenv func(string) string, name string, fallback int64) int64 {
	if v, err := strconv.ParseInt(strings.TrimSpace(getenv(name)), 10, 64); err == nil && v > 0 {
		return v
	}
	return fallback
}

// Active reports whether new requests should be captured. Cheap; called per request.
func (t *Tap) Active() bool {
	if t == nil {
		return false
	}
	until := t.pausedUntil.Load()
	return until == 0 || time.Now().UnixNano() >= until
}

func (t *Tap) pause(d time.Duration) {
	t.pausedUntil.Store(time.Now().Add(d).UnixNano())
}

func (t *Tap) reserve(n int64) bool {
	if n <= 0 {
		return true
	}
	if t.budget.Add(n) > t.maxBudget {
		t.budget.Add(-n)
		return false
	}
	return true
}

func (t *Tap) release(n int64) {
	if n > 0 {
		t.budget.Add(-n)
	}
}

// Submit queues a body (taking over its reservation) without blocking.
func (t *Tap) submit(meta Meta, body []byte, reserved int64) {
	if t == nil {
		return
	}
	if meta.GatewayHost == "" {
		meta.GatewayHost = t.host
	}
	select {
	case t.queue <- &record{meta: meta, body: body, reserved: reserved}:
	default:
		t.release(reserved)
		t.droppedQueue.Add(1)
		t.warn("request_archive.tap_queue_full; record dropped", nil)
	}
}

// SubmitFrame archives a payload the gateway already holds (a WebSocket frame);
// it copies the payload within the budget.
func (t *Tap) SubmitFrame(meta Meta, payload []byte) {
	if !t.Active() {
		return
	}
	n := int64(len(payload))
	if n > t.maxBody {
		meta.BodyBytes, meta.BodyOmitted = len(payload), "too_large"
		t.submit(meta, nil, 0)
		return
	}
	if !t.reserve(n) {
		t.droppedBudget.Add(1)
		return
	}
	meta.BodyBytes = len(payload)
	t.submit(meta, append([]byte(nil), payload...), n)
}

func (t *Tap) sendLoop() {
	var frame bytes.Buffer
	for rec := range t.queue {
		frame.Reset()
		t.send(rec, &frame)
		t.release(rec.reserved)
		rec.body = nil
		if frame.Cap() > 8<<20 {
			frame = bytes.Buffer{}
		}
		t.maybeLogStatus()
	}
}

func (t *Tap) send(rec *record, frame *bytes.Buffer) {
	defer func() {
		if r := recover(); r != nil {
			t.droppedSend.Add(1)
			t.warn("request_archive.tap_send_panic", fmt.Errorf("%v", r))
		}
	}()
	if !t.Active() {
		t.disabledHits.Add(1)
		return
	}
	line, err := json.Marshal(&rec.meta)
	if err != nil {
		t.droppedSend.Add(1)
		return
	}
	// bytes.Buffer writes only fail by panicking on out-of-memory.
	_, _ = frame.Write(line)
	_ = frame.WriteByte('\n')
	_, _ = frame.Write(rec.body)
	req, err := http.NewRequest(http.MethodPost, t.endpoint, bytes.NewReader(frame.Bytes()))
	if err != nil {
		t.droppedSend.Add(1)
		return
	}
	req.Header.Set("Content-Type", recordContentType)
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		t.droppedSend.Add(1)
		if t.failures.Add(1) >= failuresBeforeOff {
			t.pause(pauseWhenDown)
			t.failures.Store(0)
			t.warn("request_archive.tap_archive_unreachable; pausing capture", err)
		}
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	t.failures.Store(0)
	switch {
	case resp.Header.Get("X-Archive-Enabled") == "false":
		t.disabledHits.Add(1)
		t.pause(pauseWhenDisabled) // switched off in the archive service
	case resp.StatusCode == http.StatusAccepted:
		t.sent.Add(1)
	default:
		t.droppedRemote.Add(1)
		t.warn(fmt.Sprintf("request_archive.tap_rejected status=%d", resp.StatusCode), nil)
	}
}

func (t *Tap) maybeLogStatus() {
	now := time.Now().UnixNano()
	last := t.lastLog.Load()
	if now-last < int64(statusInterval) || !t.lastLog.CompareAndSwap(last, now) {
		return
	}
	logger.L().Info("request_archive.tap_status",
		zap.Int64("sent", t.sent.Load()), zap.Int64("dropped_budget", t.droppedBudget.Load()),
		zap.Int64("dropped_queue", t.droppedQueue.Load()), zap.Int64("dropped_send", t.droppedSend.Load()),
		zap.Int64("dropped_remote", t.droppedRemote.Load()), zap.Int64("while_disabled", t.disabledHits.Load()),
		zap.Int64("reserved_bytes", t.budget.Load()), zap.Bool("active", t.Active()))
}

func (t *Tap) warn(msg string, err error) {
	now := time.Now().UnixNano()
	last := t.lastWarn.Load()
	if now-last < int64(time.Minute) || !t.lastWarn.CompareAndSwap(last, now) {
		return
	}
	if err != nil {
		logger.L().Warn(msg, zap.Error(err))
		return
	}
	logger.L().Warn(msg)
}
