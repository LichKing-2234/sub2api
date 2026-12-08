//go:build unit

package handler

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

type archiveTestSettings struct {
	mu   sync.Mutex
	data map[string]string
}

func (r *archiveTestSettings) Get(_ context.Context, key string) (*service.Setting, error) {
	v, _ := r.GetValue(context.Background(), key)
	return &service.Setting{Key: key, Value: v}, nil
}
func (r *archiveTestSettings) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.data[key], nil
}
func (r *archiveTestSettings) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[key] = value
	return nil
}
func (r *archiveTestSettings) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{}, nil
}
func (r *archiveTestSettings) SetMultiple(context.Context, map[string]string) error { return nil }
func (r *archiveTestSettings) GetAll(context.Context) (map[string]string, error) {
	return map[string]string{}, nil
}
func (r *archiveTestSettings) Delete(context.Context, string) error { return nil }

type archiveTestStore struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (s *archiveTestStore) PutObject(_ context.Context, key string, body []byte, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = append([]byte(nil), body...)
	return nil
}
func (s *archiveTestStore) ListPrefixes(context.Context, string) ([]string, error) { return nil, nil }
func (s *archiveTestStore) ListKeys(context.Context, string) ([]string, error)     { return nil, nil }
func (s *archiveTestStore) DeleteKey(context.Context, string) error                { return nil }
func (s *archiveTestStore) HeadBucket(context.Context) error                       { return nil }

func (s *archiveTestStore) records(t *testing.T) []map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, data := range s.objects {
		dec, err := zstd.NewReader(bytes.NewReader(data))
		require.NoError(t, err)
		raw, err := io.ReadAll(dec)
		dec.Close()
		require.NoError(t, err)
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var rec map[string]any
			require.NoError(t, json.Unmarshal([]byte(line), &rec))
			out = append(out, rec)
		}
	}
	return out
}

func newTestRequestArchive(t *testing.T) (*RequestArchiveHandler, *service.RequestArchiveService, *archiveTestStore) {
	t.Helper()
	settings := service.DefaultRequestArchiveSettings()
	settings.ReuseBackupS3 = false
	settings.Bucket, settings.AccessKeyID, settings.SecretAccessKey = "bucket", "ak", "sk"
	raw, err := json.Marshal(settings)
	require.NoError(t, err)
	repo := &archiveTestSettings{data: map[string]string{"request_archive_config": string(raw)}}
	store := &archiveTestStore{objects: map[string][]byte{}}
	svc := service.NewRequestArchiveService(repo, nil, nil, func(context.Context, *service.BackupS3Config) (service.RequestArchiveObjectStore, error) {
		return store, nil
	})
	svc.Start()
	t.Cleanup(svc.Stop)
	require.True(t, svc.Active())
	return NewRequestArchiveHandler(svc), svc, store
}

// newArchiveRouter mirrors production order: archive (engine level) first, then
// the route chain's API key auth, then the handler reading the body.
func newArchiveRouter(h *RequestArchiveHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(h.Middleware())
	groupID := int64(3)
	authed := router.Group("", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 11, UserID: 22, GroupID: &groupID,
			Group: &service.Group{Platform: "openai"}})
		c.Next()
	})
	readBody := func(c *gin.Context) {
		_, _ = io.ReadAll(c.Request.Body)
		c.Status(http.StatusAccepted)
	}
	authed.POST("/v1/responses", readBody)
	authed.GET("/v1/responses", func(c *gin.Context) {
		requestArchiveWSTurn(c, 1, []byte(`{"type":"response.create","model":"gpt-5"}`))
		requestArchiveWSTurn(c, 1, []byte(`{"type":"response.create","model":"duplicate"}`))
		requestArchiveWSTurn(c, 2, []byte(`{"type":"response.create","model":"gpt-5","input":[]}`))
		c.Status(http.StatusOK)
	})
	router.POST("/v1/unauthenticated", readBody)
	router.POST("/api/v1/admin/thing", readBody)
	return router
}

func TestRequestArchiveCapturesGatewayBodyAsSent(t *testing.T) {
	h, svc, store := newTestRequestArchive(t)
	router := newArchiveRouter(h)

	body := `{"model":"gpt-5","input":"hello","client_metadata":{"x-codex-turn-metadata":"{\"turn_id\":\"t-1\",\"turn_trigger\":\"composer\"}"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses?alt=sse", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "codex-tui/0.170.0 (Mac OS 26.1; arm64)")
	req.Header.Set("Authorization", "Bearer sk-abcdefghijklmnopqrstuvwxyz0123")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusAccepted, rec.Code)

	// Not archived: no API key on the request, or a panel API.
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/unauthenticated", strings.NewReader(`{"a":1}`)))
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/v1/admin/thing", strings.NewReader(`{"a":1}`)))

	svc.Stop()
	records := store.records(t)
	require.Len(t, records, 1)
	got := records[0]
	require.Equal(t, "http", got["transport"])
	require.Equal(t, "/v1/responses", got["path"])
	require.Equal(t, "alt=sse", got["query"])
	require.EqualValues(t, 202, got["status"])
	require.EqualValues(t, 22, got["user_id"])
	require.EqualValues(t, 11, got["api_key_id"])
	require.EqualValues(t, 3, got["group_id"])
	require.Equal(t, "openai", got["platform"])
	require.Equal(t, true, got["codex_client"])
	require.Equal(t, "t-1", got["turn"].(map[string]any)["turn_id"])
	require.Equal(t, "gpt-5", got["body"].(map[string]any)["model"])
	require.Equal(t, "[REDACTED]", got["headers"].(map[string]any)["Authorization"].([]any)[0])
	require.Zero(t, svc.Status().ReservedBytes, "discarded captures release their budget")
}

func TestRequestArchiveDecodesCompressedBody(t *testing.T) {
	h, svc, store := newTestRequestArchive(t)
	router := newArchiveRouter(h)

	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(`{"model":"gpt-5","input":"compressed"}`))
	require.NoError(t, zw.Close())
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(gz.Bytes()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	router.ServeHTTP(httptest.NewRecorder(), req)

	svc.Stop()
	records := store.records(t)
	require.Len(t, records, 1)
	require.Equal(t, "json", records[0]["body_encoding"])
	require.Equal(t, "compressed", records[0]["body"].(map[string]any)["input"])
	require.EqualValues(t, gz.Len(), records[0]["body_bytes"], "body_bytes is the size on the wire")
}

func TestRequestArchiveWSTurnFirstCaptureWins(t *testing.T) {
	h, svc, store := newTestRequestArchive(t)
	router := newArchiveRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	router.ServeHTTP(httptest.NewRecorder(), req)

	svc.Stop()
	records := store.records(t)
	require.Len(t, records, 2)
	turns := map[float64]string{}
	for _, rec := range records {
		require.Equal(t, "ws", rec["transport"])
		require.EqualValues(t, 11, rec["api_key_id"])
		turns[rec["ws_turn"].(float64)] = rec["body"].(map[string]any)["model"].(string)
	}
	require.Equal(t, map[float64]string{1: "gpt-5", 2: "gpt-5"}, turns)
}

func TestRequestArchiveNilHandlerIsNoop(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var h *RequestArchiveHandler
	router := gin.New()
	router.Use(h.Middleware())
	router.POST("/x", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader("{}")))
	require.Equal(t, http.StatusNoContent, rec.Code)
}
