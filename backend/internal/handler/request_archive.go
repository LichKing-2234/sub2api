package handler

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/requestarchive"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

// Fork-only (LichKing-2234/sub2api): request archive tap.
//
// RequestArchiveMiddleware is one engine-level middleware (registered from
// router.go). It runs before every route chain, copies the body while the
// gateway reads it, and after the chain keeps only requests that an API key
// authenticated, i.e. gateway requests; panel APIs under /api/v1/ are skipped
// up front. Responses WebSocket turns are archived per frame by
// requestArchiveWSTurn. Everything else (redaction, S3, retention) happens in
// the separate sub2api-request-archive service.

const requestArchiveWSContextKey = "fork_request_archive_ws"

// RequestArchiveMiddleware returns the capture middleware for tap (nil tap: no-op).
func RequestArchiveMiddleware(tap *requestarchive.Tap) gin.HandlerFunc {
	return func(c *gin.Context) {
		req := c.Request
		if tap == nil || req == nil || req.URL == nil || !tap.Active() || strings.HasPrefix(req.URL.Path, "/api/v1/") {
			c.Next()
			return
		}
		started := requestarchive.Now()
		if requestArchiveIsWebSocketUpgrade(req) {
			c.Set(requestArchiveWSContextKey, &requestArchiveWSState{tap: tap, header: requestarchive.SafeHeaders(req.Header), seen: map[int]struct{}{}})
			c.Next()
			return
		}
		if !requestArchiveMethodHasBody(req.Method) {
			c.Next()
			return
		}
		capture := tap.CaptureBody(req.Body, req.ContentLength)
		if capture == nil {
			c.Next()
			return
		}
		header := requestarchive.SafeHeaders(req.Header)
		path, query := req.URL.Path, req.URL.RawQuery
		req.Body = capture
		defer func() {
			if _, ok := middleware2.GetAPIKeyFromContext(c); !ok {
				capture.Discard() // not a gateway request, or rejected before auth
				return
			}
			meta := requestArchiveMeta(c, "http", header, started)
			meta.Path, meta.Query = path, query
			meta.Status = c.Writer.Status()
			meta.DurationMs = time.Since(started).Milliseconds()
			capture.Submit(meta)
		}()
		c.Next()
	}
}

func requestArchiveMeta(c *gin.Context, transport string, header map[string][]string, started time.Time) requestarchive.Meta {
	h := http.Header(header)
	meta := requestarchive.Meta{
		Time:        started.UTC(),
		Transport:   transport,
		Method:      c.Request.Method,
		Route:       c.FullPath(),
		ClientIP:    c.ClientIP(),
		Headers:     header,
		CodexClient: openai.IsCodexOfficialClientByHeaders(h.Get("User-Agent"), h.Get("Originator")),
	}
	if c.Request.URL != nil {
		meta.Path, meta.Query = c.Request.URL.Path, c.Request.URL.RawQuery
	}
	ctx := c.Request.Context()
	if v, _ := ctx.Value(ctxkey.ClientRequestID).(string); v != "" {
		meta.ClientRequestID = v
	}
	if v, _ := ctx.Value(ctxkey.RequestID).(string); v != "" {
		meta.RequestID = v
	}
	if apiKey, ok := middleware2.GetAPIKeyFromContext(c); ok && apiKey != nil {
		meta.APIKeyID = apiKey.ID
		meta.UserID = apiKey.UserID
		if apiKey.GroupID != nil {
			groupID := *apiKey.GroupID
			meta.GroupID = &groupID
		}
		if apiKey.Group != nil {
			meta.Platform = apiKey.Group.Platform
		}
	}
	return meta
}

func requestArchiveMethodHasBody(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return true
	}
	return false
}

func requestArchiveIsWebSocketUpgrade(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket")
}

// requestArchiveWSState archives the frames of one Responses WebSocket connection.
type requestArchiveWSState struct {
	tap    *requestarchive.Tap
	header map[string][]string

	metaOnce sync.Once
	base     requestarchive.Meta

	mu   sync.Mutex
	seen map[int]struct{}
}

// requestArchiveWSTurn archives one turn frame of a Responses WebSocket
// connection; the first capture of a turn wins. No-op when the tap is off.
func requestArchiveWSTurn(c *gin.Context, turn int, payload []byte) {
	if c == nil || len(payload) == 0 {
		return
	}
	v, ok := c.Get(requestArchiveWSContextKey)
	if !ok {
		return
	}
	st, _ := v.(*requestArchiveWSState)
	if st == nil || !st.tap.Active() {
		return
	}
	// Auth has run by the time frames arrive, so the key is known now.
	st.metaOnce.Do(func() { st.base = requestArchiveMeta(c, "ws", st.header, requestarchive.Now()) })
	if st.base.APIKeyID == 0 {
		return
	}
	st.mu.Lock()
	if _, dup := st.seen[turn]; dup {
		st.mu.Unlock()
		return
	}
	st.seen[turn] = struct{}{}
	st.mu.Unlock()

	meta := st.base
	meta.Time = requestarchive.Now().UTC()
	meta.WSTurn = turn
	st.tap.SubmitFrame(meta, payload)
}
