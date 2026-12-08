package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// Fork-only (LichKing-2234/sub2api): request archive.
//
// Every gateway request (headers + full body, credentials redacted) is uploaded to
// S3 as zstd-compressed JSON Lines for offline analysis. Archiving is best-effort
// and never blocks or fails a request: capture copies the body into a bounded byte
// budget, background encoders batch and compress records, an uploader writes the
// objects, and whatever does not fit is dropped and counted.
//
// Object layout (UTC): <prefix>dt=YYYY-MM-DD/hour=HH/<host>-<unixms>-<seq>.jsonl.zst
// A janitor deletes dt= folders older than RetentionDays.

const (
	requestArchiveRecordVersion   = 1
	requestArchiveMaxBodyBytes    = 64 << 20
	requestArchiveBudgetBytes     = 256 << 20
	requestArchiveQueueLen        = 4096
	requestArchiveEncoderCount    = 2
	requestArchiveBatchMaxBytes   = 32 << 20
	requestArchiveBatchMaxAge     = time.Minute
	requestArchiveUploadQueueLen  = 4
	requestArchiveUploadAttempts  = 3
	requestArchivePutTimeout      = 2 * time.Minute
	requestArchiveRefreshInterval = time.Minute
	requestArchiveJanitorDelay    = 5 * time.Minute
	requestArchiveJanitorInterval = 6 * time.Hour
	requestArchiveStopTimeout     = 8 * time.Second
	requestArchiveWarnInterval    = time.Minute
	requestArchiveContentType     = "application/zstd"
)

// RequestArchiveObjectStore is the S3 surface the archive needs.
type RequestArchiveObjectStore interface {
	PutObject(ctx context.Context, key string, body []byte, contentType string) error
	// ListPrefixes returns the common prefixes directly under prefix (delimiter "/").
	ListPrefixes(ctx context.Context, prefix string) ([]string, error)
	// ListKeys returns every object key under prefix.
	ListKeys(ctx context.Context, prefix string) ([]string, error)
	DeleteKey(ctx context.Context, key string) error
	HeadBucket(ctx context.Context) error
}

// RequestArchiveStoreFactory builds an object store from an S3 configuration.
type RequestArchiveStoreFactory func(ctx context.Context, cfg *BackupS3Config) (RequestArchiveObjectStore, error)

// RequestArchiveRecord is one archived request, written as one JSON line. The
// exported fields are metadata; the encoder appends the body as "body" (JSON,
// embedded as-is after redaction), "body_text" or "body_b64".
type RequestArchiveRecord struct {
	Version         int                 `json:"v"`
	Time            time.Time           `json:"ts"`
	Transport       string              `json:"transport"`
	WSTurn          int                 `json:"ws_turn,omitempty"`
	Host            string              `json:"host,omitempty"`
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
	UserAgent       string              `json:"user_agent,omitempty"`
	Originator      string              `json:"originator,omitempty"`
	CodexClient     bool                `json:"codex_client"`
	Turn            *CodexTurnMeta      `json:"turn,omitempty"`
	Headers         map[string][]string `json:"headers,omitempty"`
	ContentType     string              `json:"content_type,omitempty"`
	BodyBytes       int                 `json:"body_bytes"`
	BodyEncoding    string              `json:"body_encoding,omitempty"`
	BodyOmitted     string              `json:"body_omitted,omitempty"`
	Redactions      int                 `json:"redactions,omitempty"`

	header         http.Header
	headerTurnMeta bool
	body           []byte
	reserved       int64
}

// SetHeader keeps a copy of the request headers. useForTurnMeta lets the encoder
// fall back to the x-codex-turn-metadata header when the body carries none.
func (r *RequestArchiveRecord) SetHeader(h http.Header, useForTurnMeta bool) {
	if r == nil || h == nil {
		return
	}
	r.header = h.Clone()
	r.headerTurnMeta = useForTurnMeta
	r.UserAgent = h.Get("User-Agent")
	r.Originator = h.Get("Originator")
	r.ContentType = h.Get("Content-Type")
}

// CopyRequestMeta copies the per-request metadata (not time, body or budget) from a template.
func (r *RequestArchiveRecord) CopyRequestMeta(from *RequestArchiveRecord) {
	if r == nil || from == nil {
		return
	}
	r.Transport = from.Transport
	r.ClientRequestID = from.ClientRequestID
	r.RequestID = from.RequestID
	r.Method = from.Method
	r.Path = from.Path
	r.Route = from.Route
	r.Query = from.Query
	r.UserID = from.UserID
	r.APIKeyID = from.APIKeyID
	if from.GroupID != nil {
		g := *from.GroupID
		r.GroupID = &g
	}
	r.Platform = from.Platform
	r.ClientIP = from.ClientIP
}

// RequestArchiveService captures, batches, uploads and expires archived requests.
type RequestArchiveService struct {
	settingRepo SettingRepository
	encryptor   SecretEncryptor
	backup      *BackupService
	factory     RequestArchiveStoreFactory
	host        string
	now         func() time.Time

	stateMu   sync.RWMutex
	state     *requestArchiveState
	stateNote string
	active    atomic.Bool

	budget  atomic.Int64
	records chan *RequestArchiveRecord
	uploads chan *requestArchiveObject
	seq     atomic.Uint64

	stats    requestArchiveCounters
	lastWarn atomic.Int64

	startOnce  sync.Once
	stopOnce   sync.Once
	stopCh     chan struct{}
	stopped    atomic.Bool
	draining   atomic.Bool // process is shutting down: flush every batch within a second
	encoders   sync.WaitGroup
	uploaders  sync.WaitGroup
	background sync.WaitGroup
}

type requestArchiveState struct {
	settings    RequestArchiveSettings
	store       RequestArchiveObjectStore
	bucket      string
	fingerprint string
}

type requestArchiveObject struct {
	key     string // relative to the prefix
	data    []byte
	records int
}

type requestArchiveCounters struct {
	captured        atomic.Int64
	encoded         atomic.Int64
	uploadedRecords atomic.Int64
	uploadedObjects atomic.Int64
	uploadedBytes   atomic.Int64
	droppedBudget   atomic.Int64
	droppedQueue    atomic.Int64
	droppedUpload   atomic.Int64
	droppedInactive atomic.Int64
	encodeErrors    atomic.Int64
	expiredObjects  atomic.Int64
	lastUploadUnix  atomic.Int64

	mu      sync.Mutex
	lastErr string
}

// RequestArchiveStatus is shown on the admin page.
type RequestArchiveStatus struct {
	Active          bool       `json:"active"`
	Note            string     `json:"note,omitempty"`
	Bucket          string     `json:"bucket,omitempty"`
	Prefix          string     `json:"prefix,omitempty"`
	RetentionDays   int        `json:"retention_days"`
	Captured        int64      `json:"captured"`
	UploadedRecords int64      `json:"uploaded_records"`
	UploadedObjects int64      `json:"uploaded_objects"`
	UploadedBytes   int64      `json:"uploaded_bytes"`
	DroppedBudget   int64      `json:"dropped_budget"`
	DroppedQueue    int64      `json:"dropped_queue"`
	DroppedUpload   int64      `json:"dropped_upload"`
	DroppedInactive int64      `json:"dropped_inactive"`
	EncodeErrors    int64      `json:"encode_errors"`
	ExpiredObjects  int64      `json:"expired_objects"`
	QueuedRecords   int        `json:"queued_records"`
	ReservedBytes   int64      `json:"reserved_bytes"`
	LastUploadAt    *time.Time `json:"last_upload_at,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
}

// NewRequestArchiveService builds the service; call Start to begin archiving.
func NewRequestArchiveService(settingRepo SettingRepository, encryptor SecretEncryptor, backup *BackupService, factory RequestArchiveStoreFactory) *RequestArchiveService {
	return &RequestArchiveService{
		settingRepo: settingRepo,
		encryptor:   encryptor,
		backup:      backup,
		factory:     factory,
		host:        requestArchiveHostname(),
		now:         time.Now,
		records:     make(chan *RequestArchiveRecord, requestArchiveQueueLen),
		uploads:     make(chan *requestArchiveObject, requestArchiveUploadQueueLen),
		stopCh:      make(chan struct{}),
	}
}

// Start resolves the settings and starts the background workers (idempotent).
func (s *RequestArchiveService) Start() {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		s.Refresh(ctx)
		cancel()
		for i := 0; i < requestArchiveEncoderCount; i++ {
			s.encoders.Add(1)
			go s.encodeLoop()
		}
		s.uploaders.Add(1)
		go s.uploadLoop()
		s.background.Add(2)
		go s.refreshLoop()
		go s.janitorLoop()
	})
}

// Stop flushes what is queued (bounded by requestArchiveStopTimeout) and stops.
func (s *RequestArchiveService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		s.stopped.Store(true)
		s.active.Store(false)
		close(s.stopCh)
		s.encoders.Wait()
		// Only encoders send to uploads, and they have all returned.
		close(s.uploads)
		done := make(chan struct{})
		go func() {
			s.uploaders.Wait()
			s.background.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(requestArchiveStopTimeout):
			logger.L().Warn("request_archive.stop_timeout; pending archive objects dropped")
		}
	})
}

// Active reports whether new requests should be captured. Cheap; called per request.
func (s *RequestArchiveService) Active() bool {
	return s != nil && !s.stopped.Load() && s.active.Load()
}

// Refresh re-reads the settings and rebuilds the S3 client when the target changed.
func (s *RequestArchiveService) Refresh(ctx context.Context) {
	if s == nil {
		return
	}
	state, note, err := s.resolveState(ctx)
	if err != nil {
		note = err.Error()
	}
	s.stateMu.Lock()
	changed := (s.state == nil) != (state == nil) || s.stateNote != note
	s.state = state
	s.stateNote = note
	s.stateMu.Unlock()
	s.active.Store(state != nil && !s.stopped.Load())
	if changed {
		if state != nil {
			logger.L().Info("request_archive.active",
				zap.String("bucket", state.bucket), zap.String("prefix", state.settings.Prefix),
				zap.Int("retention_days", state.settings.RetentionDays))
		} else {
			logger.L().Info("request_archive.inactive", zap.String("reason", note))
		}
	}
}

func (s *RequestArchiveService) resolveState(ctx context.Context) (*requestArchiveState, string, error) {
	settings, err := s.effectiveSettings(ctx)
	if err != nil {
		return nil, "", err
	}
	if !settings.Enabled {
		return nil, "disabled", nil
	}
	cfg, err := s.toS3Config(ctx, settings)
	if err != nil {
		return nil, "", err
	}
	if !cfg.IsConfigured() {
		return nil, "", ErrRequestArchiveIncomplete
	}
	fingerprint := requestArchiveFingerprint(cfg)
	if cur := s.currentState(); cur != nil && cur.fingerprint == fingerprint {
		next := *cur
		next.settings = *settings
		return &next, "", nil
	}
	if s.factory == nil {
		return nil, "", errors.New("request archive storage factory is unavailable")
	}
	store, err := s.factory(ctx, cfg)
	if err != nil {
		return nil, "", fmt.Errorf("build request archive S3 client: %w", err)
	}
	return &requestArchiveState{settings: *settings, store: store, bucket: cfg.Bucket, fingerprint: fingerprint}, "", nil
}

func (s *RequestArchiveService) currentState() *requestArchiveState {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.state
}

// Begin reserves budget for one request body and copies it (the gateway may reuse
// the original buffer after the request). It returns nil when archiving is
// inactive or the byte budget is exhausted; bodies over the size cap are recorded
// without content.
func (s *RequestArchiveService) Begin(body []byte) *RequestArchiveRecord {
	if !s.Active() {
		return nil
	}
	rec := &RequestArchiveRecord{
		Version:   requestArchiveRecordVersion,
		Time:      s.now().UTC(),
		Host:      s.host,
		BodyBytes: len(body),
	}
	switch {
	case len(body) > requestArchiveMaxBodyBytes:
		rec.BodyOmitted = "too_large"
	case len(body) > 0:
		n := int64(len(body))
		if s.budget.Add(n) > requestArchiveBudgetBytes {
			s.budget.Add(-n)
			s.stats.droppedBudget.Add(1)
			return nil
		}
		rec.reserved = n
		rec.body = append([]byte(nil), body...)
	}
	return rec
}

// Submit queues a record without blocking; a full queue drops it.
func (s *RequestArchiveService) Submit(rec *RequestArchiveRecord) {
	if s == nil || rec == nil {
		return
	}
	if s.stopped.Load() {
		s.release(rec)
		return
	}
	select {
	case s.records <- rec:
		s.stats.captured.Add(1)
	default:
		s.release(rec)
		s.stats.droppedQueue.Add(1)
		s.warn("request_archive.queue_full; request not archived", nil)
	}
}

// Discard releases a record that will not be submitted.
func (s *RequestArchiveService) Discard(rec *RequestArchiveRecord) {
	if s != nil {
		s.release(rec)
	}
}

func (s *RequestArchiveService) release(rec *RequestArchiveRecord) {
	if rec == nil {
		return
	}
	if rec.reserved > 0 {
		s.budget.Add(-rec.reserved)
		rec.reserved = 0
	}
	rec.body = nil
}

type requestArchiveBatch struct {
	opened  time.Time
	buf     *bytes.Buffer
	records int
}

func (s *RequestArchiveService) encodeLoop() {
	defer s.encoders.Done()
	zw, err := zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.SpeedDefault),
		zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(4<<20))
	if err != nil {
		logger.L().Error("request_archive.encoder_init_failed; archiving disabled for this worker", zap.Error(err))
		return
	}
	var (
		batch *requestArchiveBatch
		line  bytes.Buffer
	)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	flush := func() {
		if batch == nil {
			return
		}
		if err := zw.Close(); err != nil {
			s.stats.encodeErrors.Add(int64(batch.records))
		} else {
			s.queueObject(batch)
		}
		batch = nil
	}
	encode := func(rec *RequestArchiveRecord) {
		defer s.release(rec)
		if batch == nil {
			batch = &requestArchiveBatch{opened: s.now().UTC(), buf: &bytes.Buffer{}}
			zw.Reset(batch.buf)
		}
		line.Reset()
		if err := safeEncodeRequestArchiveLine(rec, &line); err != nil {
			s.stats.encodeErrors.Add(1)
			s.warn("request_archive.encode_failed; request not archived", err)
			return
		}
		if _, err := zw.Write(line.Bytes()); err != nil {
			s.stats.encodeErrors.Add(1)
			return
		}
		batch.records++
		s.stats.encoded.Add(1)
		if line.Cap() > 8<<20 {
			line = bytes.Buffer{}
		}
		if batch.buf.Len() >= requestArchiveBatchMaxBytes {
			flush()
		}
	}

	for {
		select {
		case rec := <-s.records:
			encode(rec)
		case <-ticker.C:
			if batch != nil && (s.draining.Load() || s.now().Sub(batch.opened) >= requestArchiveBatchMaxAge) {
				flush()
			}
		case <-s.stopCh:
			for {
				select {
				case rec := <-s.records:
					encode(rec)
				default:
					flush()
					return
				}
			}
		}
	}
}

func (s *RequestArchiveService) queueObject(batch *requestArchiveBatch) {
	if batch == nil || batch.records == 0 {
		return
	}
	obj := &requestArchiveObject{
		key:     requestArchiveObjectKey(batch.opened, s.host, s.seq.Add(1)),
		data:    batch.buf.Bytes(),
		records: batch.records,
	}
	select {
	case s.uploads <- obj:
	default:
		s.stats.droppedUpload.Add(int64(obj.records))
		s.warn("request_archive.upload_queue_full; archive object dropped", nil, zap.Int("records", obj.records))
	}
}

// safeEncodeRequestArchiveLine turns a panic on unexpected input into an error:
// the encoder runs in a background goroutine, where a panic would end the process.
func safeEncodeRequestArchiveLine(rec *RequestArchiveRecord, dst *bytes.Buffer) (err error) {
	defer func() {
		if r := recover(); r != nil {
			dst.Reset()
			err = fmt.Errorf("encode panic: %v", r)
		}
	}()
	return encodeRequestArchiveLine(rec, dst)
}

// encodeRequestArchiveLine writes one record as a JSON line. Credentials are
// redacted here, off the request path.
func encodeRequestArchiveLine(rec *RequestArchiveRecord, dst *bytes.Buffer) error {
	redactions := 0
	if rec.header != nil {
		headers, n := redactRequestArchiveHeaders(rec.header)
		rec.Headers = headers
		redactions += n
	}
	if rec.Query != "" {
		query, n := redactRequestArchiveQuery(rec.Query)
		rec.Query = query
		redactions += n
	}

	var turnHeader http.Header
	if rec.headerTurnMeta {
		turnHeader = rec.header
	}
	body := rec.body
	if encoding := rec.header.Get("Content-Encoding"); encoding != "" && len(body) > 0 {
		// Captured before the gateway decodes it; undecodable bodies stay raw (base64).
		decoded, ok := decodeRequestArchiveBody(body, encoding)
		if ok {
			body = decoded
		} else {
			rec.ContentType = "application/octet-stream"
		}
	}
	rec.Turn = ExtractCodexTurnMeta(turnHeader, body)

	var bodyKey string
	var bodyValue []byte
	if len(body) > 0 {
		switch {
		case requestArchiveLooksJSON(body) && gjson.ValidBytes(body):
			redacted, n := redactRequestArchiveJSON(body)
			redactions += n
			if bytes.ContainsAny(redacted, "\n\r") {
				// Whitespace newlines would break the one-record-per-line framing.
				var compact bytes.Buffer
				if err := json.Compact(&compact, redacted); err != nil {
					return err
				}
				redacted = compact.Bytes()
			}
			bodyKey, bodyValue = "body", redacted
			rec.BodyEncoding = "json"
		case requestArchiveIsTextual(rec.ContentType) && utf8.Valid(body):
			text, n := redactRequestArchiveText(string(body))
			redactions += n
			var quoted bytes.Buffer
			enc := json.NewEncoder(&quoted)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(text); err != nil {
				return err
			}
			bodyKey, bodyValue = "body_text", bytes.TrimRight(quoted.Bytes(), "\n")
			rec.BodyEncoding = "text"
		default:
			encoded := make([]byte, base64.StdEncoding.EncodedLen(len(body))+2)
			encoded[0] = '"'
			base64.StdEncoding.Encode(encoded[1:], body)
			encoded[len(encoded)-1] = '"'
			bodyKey, bodyValue = "body_b64", encoded
			rec.BodyEncoding = "base64"
		}
	} else if rec.BodyOmitted != "" {
		rec.BodyEncoding = "omitted"
	}
	rec.Redactions = redactions
	rec.CodexClient = openai.IsCodexOfficialClientByHeaders(rec.UserAgent, rec.Originator)

	meta, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if bodyKey == "" {
		dst.Write(meta)
		dst.WriteByte('\n')
		return nil
	}
	dst.Write(meta[:len(meta)-1])
	dst.WriteString(`,"`)
	dst.WriteString(bodyKey)
	dst.WriteString(`":`)
	dst.Write(bodyValue)
	dst.WriteString("}\n")
	return nil
}

func requestArchiveLooksJSON(body []byte) bool {
	for _, ch := range body {
		switch ch {
		case ' ', '\t', '\n', '\r':
			continue
		case '{', '[':
			return true
		default:
			return false
		}
	}
	return false
}

func requestArchiveIsTextual(contentType string) bool {
	ct := strings.ToLower(contentType)
	return strings.HasPrefix(ct, "text/") ||
		strings.Contains(ct, "x-www-form-urlencoded") ||
		strings.Contains(ct, "xml")
}

func (s *RequestArchiveService) uploadLoop() {
	defer s.uploaders.Done()
	for obj := range s.uploads {
		s.safeUpload(obj)
	}
}

// safeUpload keeps a panic in the S3 client from ending the process.
func (s *RequestArchiveService) safeUpload(obj *requestArchiveObject) {
	defer func() {
		if r := recover(); r != nil {
			s.stats.droppedUpload.Add(int64(obj.records))
			s.setLastError(fmt.Errorf("upload panic: %v", r))
		}
	}()
	s.uploadObject(obj)
}

func (s *RequestArchiveService) uploadObject(obj *requestArchiveObject) {
	state := s.currentState()
	if state == nil || state.store == nil {
		s.stats.droppedInactive.Add(int64(obj.records))
		return
	}
	key := state.settings.Prefix + obj.key
	attempts, timeout := requestArchiveUploadAttempts, requestArchivePutTimeout
	if s.stopped.Load() {
		attempts, timeout = 1, 5*time.Second
	}
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt*attempt) * 2 * time.Second)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err = state.store.PutObject(ctx, key, obj.data, requestArchiveContentType)
		cancel()
		if err == nil {
			s.stats.uploadedObjects.Add(1)
			s.stats.uploadedRecords.Add(int64(obj.records))
			s.stats.uploadedBytes.Add(int64(len(obj.data)))
			s.stats.lastUploadUnix.Store(s.now().Unix())
			return
		}
	}
	s.stats.droppedUpload.Add(int64(obj.records))
	s.setLastError(err)
	s.warn("request_archive.upload_failed; archive object dropped", err, zap.String("key", key), zap.Int("records", obj.records))
}

func (s *RequestArchiveService) refreshLoop() {
	defer s.background.Done()
	ticker := time.NewTicker(requestArchiveRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.safeRefresh()
		case <-s.stopCh:
			return
		}
	}
}

func (s *RequestArchiveService) safeRefresh() {
	defer func() {
		if r := recover(); r != nil {
			s.setLastError(fmt.Errorf("refresh panic: %v", r))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.Refresh(ctx)
}

func (s *RequestArchiveService) janitorLoop() {
	defer s.background.Done()
	timer := time.NewTimer(requestArchiveJanitorDelay)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			s.runCleanup()
			timer.Reset(requestArchiveJanitorInterval)
		case <-s.stopCh:
			return
		}
	}
}

func (s *RequestArchiveService) runCleanup() {
	defer func() {
		if r := recover(); r != nil {
			s.setLastError(fmt.Errorf("cleanup panic: %v", r))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if _, err := s.CleanupExpired(ctx); err != nil {
		s.setLastError(err)
		s.warn("request_archive.cleanup_failed", err)
	}
}

// CleanupExpired deletes the dt=YYYY-MM-DD folders older than the retention window
// and returns how many objects it removed. Only keys under <prefix>dt=<date>/ are touched.
func (s *RequestArchiveService) CleanupExpired(ctx context.Context) (int, error) {
	state := s.currentState()
	if state == nil || state.store == nil || state.settings.RetentionDays <= 0 {
		return 0, nil
	}
	prefix := state.settings.Prefix
	folders, err := state.store.ListPrefixes(ctx, prefix)
	if err != nil {
		return 0, fmt.Errorf("list archive folders: %w", err)
	}
	cutoff := s.now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -state.settings.RetentionDays)
	deleted := 0
	for _, folder := range folders {
		day, ok := parseRequestArchiveDay(strings.TrimPrefix(folder, prefix))
		if !ok || !day.Before(cutoff) {
			continue
		}
		keys, err := state.store.ListKeys(ctx, folder)
		if err != nil {
			return deleted, fmt.Errorf("list %s: %w", folder, err)
		}
		for _, key := range keys {
			if !strings.HasPrefix(key, folder) {
				continue
			}
			if err := state.store.DeleteKey(ctx, key); err != nil {
				return deleted, fmt.Errorf("delete %s: %w", key, err)
			}
			deleted++
			s.stats.expiredObjects.Add(1)
		}
	}
	return deleted, nil
}

// parseRequestArchiveDay parses "dt=YYYY-MM-DD/" folder names.
func parseRequestArchiveDay(folder string) (time.Time, bool) {
	name := strings.TrimSuffix(folder, "/")
	if !strings.HasPrefix(name, "dt=") || strings.Contains(name, "/") {
		return time.Time{}, false
	}
	day, err := time.Parse("2006-01-02", strings.TrimPrefix(name, "dt="))
	if err != nil {
		return time.Time{}, false
	}
	return day.UTC(), true
}

func requestArchiveObjectKey(opened time.Time, host string, seq uint64) string {
	t := opened.UTC()
	return fmt.Sprintf("dt=%s/hour=%02d/%s-%d-%06d.jsonl.zst", t.Format("2006-01-02"), t.Hour(), host, t.UnixMilli(), seq)
}

// Status returns counters and the resolved target for the admin page.
func (s *RequestArchiveService) Status() RequestArchiveStatus {
	if s == nil {
		return RequestArchiveStatus{}
	}
	st := RequestArchiveStatus{
		Active:          s.Active(),
		Captured:        s.stats.captured.Load(),
		UploadedRecords: s.stats.uploadedRecords.Load(),
		UploadedObjects: s.stats.uploadedObjects.Load(),
		UploadedBytes:   s.stats.uploadedBytes.Load(),
		DroppedBudget:   s.stats.droppedBudget.Load(),
		DroppedQueue:    s.stats.droppedQueue.Load(),
		DroppedUpload:   s.stats.droppedUpload.Load(),
		DroppedInactive: s.stats.droppedInactive.Load(),
		EncodeErrors:    s.stats.encodeErrors.Load(),
		ExpiredObjects:  s.stats.expiredObjects.Load(),
		QueuedRecords:   len(s.records),
		ReservedBytes:   s.budget.Load(),
	}
	s.stateMu.RLock()
	if s.state != nil {
		st.Bucket = s.state.bucket
		st.Prefix = s.state.settings.Prefix
		st.RetentionDays = s.state.settings.RetentionDays
	}
	st.Note = s.stateNote
	s.stateMu.RUnlock()
	if unix := s.stats.lastUploadUnix.Load(); unix > 0 {
		t := time.Unix(unix, 0).UTC()
		st.LastUploadAt = &t
	}
	s.stats.mu.Lock()
	st.LastError = s.stats.lastErr
	s.stats.mu.Unlock()
	return st
}

func (s *RequestArchiveService) setLastError(err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	if len(msg) > 300 {
		msg = msg[:300]
	}
	s.stats.mu.Lock()
	s.stats.lastErr = msg
	s.stats.mu.Unlock()
}

// warn logs at most once per requestArchiveWarnInterval.
func (s *RequestArchiveService) warn(msg string, err error, fields ...zap.Field) {
	now := time.Now().UnixNano()
	last := s.lastWarn.Load()
	if now-last < int64(requestArchiveWarnInterval) || !s.lastWarn.CompareAndSwap(last, now) {
		return
	}
	if err != nil {
		fields = append(fields, zap.Error(err))
	}
	logger.L().Warn(msg, fields...)
}

func requestArchiveFingerprint(cfg *BackupS3Config) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		cfg.Endpoint, cfg.Region, cfg.Bucket, cfg.AccessKeyID, cfg.SecretAccessKey, fmt.Sprint(cfg.ForcePathStyle),
	}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

func requestArchiveHostname() string {
	name, _ := os.Hostname()
	var b strings.Builder
	for _, ch := range name {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '-', ch == '_', ch == '.':
			b.WriteRune(ch)
		}
		if b.Len() >= 63 {
			break
		}
	}
	if b.Len() == 0 {
		return "sub2api"
	}
	return b.String()
}
