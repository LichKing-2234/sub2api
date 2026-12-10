//go:build unit

package handler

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

	"github.com/Wei-Shaw/sub2api/internal/requestarchive"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type archiveSink struct {
	mu     sync.Mutex
	metas  []requestarchive.Meta
	bodies []string
}

func newArchiveSink(t *testing.T) (*archiveSink, *requestarchive.Tap) {
	sink := &archiveSink{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		nl := bytes.IndexByte(raw, '\n')
		var meta requestarchive.Meta
		require.NoError(t, json.Unmarshal(raw[:nl], &meta))
		sink.mu.Lock()
		sink.metas = append(sink.metas, meta)
		sink.bodies = append(sink.bodies, string(raw[nl+1:]))
		sink.mu.Unlock()
		w.Header().Set("X-Archive-Enabled", "true")
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	tap := requestarchive.NewFromEnv(func(k string) string {
		return map[string]string{"GATEWAY_REQUEST_ARCHIVE_URL": srv.URL, "GATEWAY_REQUEST_ARCHIVE_SENDERS": "1"}[k]
	}, nil)
	require.NotNil(t, tap)
	return sink, tap
}

func (s *archiveSink) wait(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		got := len(s.metas)
		s.mu.Unlock()
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("archived %d records, want %d", got, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// newArchiveRouter mirrors production order: the tap (engine level) first, then
// the route chain's API key auth, then the handler reading the body.
func newArchiveRouter(tap *requestarchive.Tap) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestArchiveMiddleware(tap))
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

func TestRequestArchiveTapSendsGatewayRequests(t *testing.T) {
	sink, tap := newArchiveSink(t)
	router := newArchiveRouter(tap)

	body := `{"model":"gpt-5","input":"hello"}`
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

	sink.wait(t, 1)
	time.Sleep(50 * time.Millisecond)
	sink.mu.Lock()
	defer sink.mu.Unlock()
	require.Len(t, sink.metas, 1)
	got := sink.metas[0]
	require.Equal(t, body, sink.bodies[0])
	require.Equal(t, "http", got.Transport)
	require.Equal(t, "/v1/responses", got.Path)
	require.Equal(t, "alt=sse", got.Query)
	require.Equal(t, 202, got.Status)
	require.EqualValues(t, 22, got.UserID)
	require.EqualValues(t, 11, got.APIKeyID)
	require.EqualValues(t, 3, *got.GroupID)
	require.Equal(t, "openai", got.Platform)
	require.True(t, got.CodexClient)
	require.Equal(t, []string{"[REDACTED]"}, got.Headers["Authorization"], "raw keys never leave the gateway")
}

func TestRequestArchiveWSTurnFirstCaptureWins(t *testing.T) {
	sink, tap := newArchiveSink(t)
	router := newArchiveRouter(tap)
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	router.ServeHTTP(httptest.NewRecorder(), req)

	sink.wait(t, 2)
	time.Sleep(50 * time.Millisecond)
	sink.mu.Lock()
	defer sink.mu.Unlock()
	require.Len(t, sink.metas, 2)
	turns := map[int]string{}
	for i, m := range sink.metas {
		require.Equal(t, "ws", m.Transport)
		require.EqualValues(t, 11, m.APIKeyID)
		turns[m.WSTurn] = sink.bodies[i]
	}
	require.Contains(t, turns[1], `"model":"gpt-5"`)
	require.Contains(t, turns[2], `"input":[]`)
}

func TestRequestArchiveNilTapIsNoop(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestArchiveMiddleware(nil))
	router.POST("/x", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader("{}")))
	require.Equal(t, http.StatusNoContent, rec.Code)
}
