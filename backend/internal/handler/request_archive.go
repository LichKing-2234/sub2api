package handler

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Fork-only (LichKing-2234/sub2api): request archive capture and admin settings.
//
// Middleware is one engine-level middleware (see routes/request_archive.go). It
// runs before the route chain, records the body bytes while the gateway reads
// them, and after the chain keeps only requests that an API key authenticated,
// i.e. gateway requests. Panel APIs under /api/v1/ are skipped up front.
// Responses WebSocket turns are archived per frame via requestArchiveWSTurn.

const requestArchiveWSContextKey = "fork_request_archive_ws"

// RequestArchiveHandler captures gateway requests and serves the archive settings.
type RequestArchiveHandler struct {
	svc *service.RequestArchiveService
}

// NewRequestArchiveHandler wraps the archive service; nil is allowed (no-op).
func NewRequestArchiveHandler(svc *service.RequestArchiveService) *RequestArchiveHandler {
	return &RequestArchiveHandler{svc: svc}
}

// Middleware is the engine-level capture middleware.
func (h *RequestArchiveHandler) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) { h.around(c, c.Next) }
}

func (h *RequestArchiveHandler) around(c *gin.Context, next func()) {
	req := c.Request
	if h == nil || h.svc == nil || req == nil || req.URL == nil || !h.svc.Active() ||
		strings.HasPrefix(req.URL.Path, "/api/v1/") {
		next()
		return
	}
	started := time.Now()
	if requestArchiveIsWebSocketUpgrade(req) {
		c.Set(requestArchiveWSContextKey, &requestArchiveWSState{svc: h.svc, header: req.Header.Clone(), seen: map[int]struct{}{}})
		next()
		return
	}
	if !requestArchiveMethodHasBody(req.Method) {
		next()
		return
	}
	capture := h.svc.CaptureBody(req.Body, req.ContentLength)
	if capture == nil {
		next()
		return
	}
	header := req.Header.Clone()
	path, query := req.URL.Path, req.URL.RawQuery
	req.Body = capture
	defer func() {
		if _, ok := middleware2.GetAPIKeyFromContext(c); !ok {
			capture.Discard() // not a gateway request (or rejected before auth)
			return
		}
		rec := capture.Record(started)
		requestArchiveFillMeta(rec, c, "http")
		rec.Path, rec.Query = path, query
		rec.Status = c.Writer.Status()
		rec.DurationMs = time.Since(started).Milliseconds()
		rec.SetHeader(header, true)
		h.svc.Submit(rec)
	}()
	next()
}

func requestArchiveFillMeta(rec *service.RequestArchiveRecord, c *gin.Context, transport string) {
	rec.Transport = transport
	rec.Method = c.Request.Method
	if c.Request.URL != nil {
		rec.Path = c.Request.URL.Path
		rec.Query = c.Request.URL.RawQuery
	}
	rec.Route = c.FullPath()
	rec.ClientIP = c.ClientIP()
	ctx := c.Request.Context()
	if v, _ := ctx.Value(ctxkey.ClientRequestID).(string); v != "" {
		rec.ClientRequestID = v
	}
	if v, _ := ctx.Value(ctxkey.RequestID).(string); v != "" {
		rec.RequestID = v
	}
	if apiKey, ok := middleware2.GetAPIKeyFromContext(c); ok && apiKey != nil {
		rec.APIKeyID = apiKey.ID
		rec.UserID = apiKey.UserID
		if apiKey.GroupID != nil {
			groupID := *apiKey.GroupID
			rec.GroupID = &groupID
		}
		if apiKey.Group != nil {
			rec.Platform = apiKey.Group.Platform
		}
	}
}

func requestArchiveMethodHasBody(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return true
	}
	return false
}

func requestArchiveIsWebSocketUpgrade(r *http.Request) bool {
	return r.Method == http.MethodGet &&
		strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket")
}

// requestArchiveWSState archives the frames of one Responses WebSocket connection.
type requestArchiveWSState struct {
	svc    *service.RequestArchiveService
	header http.Header

	metaOnce sync.Once
	base     service.RequestArchiveRecord

	mu   sync.Mutex
	seen map[int]struct{}
}

// requestArchiveWSTurn archives one turn frame of a Responses WebSocket
// connection; the first capture of a turn wins. No-op when archiving is off.
func requestArchiveWSTurn(c *gin.Context, turn int, payload []byte) {
	if c == nil || len(payload) == 0 {
		return
	}
	v, ok := c.Get(requestArchiveWSContextKey)
	if !ok {
		return
	}
	st, _ := v.(*requestArchiveWSState)
	if st == nil {
		return
	}
	// Auth has run by the time frames arrive, so the key is known now.
	st.metaOnce.Do(func() { requestArchiveFillMeta(&st.base, c, "ws") })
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

	rec := st.svc.Begin(payload)
	if rec == nil {
		return
	}
	rec.CopyRequestMeta(&st.base)
	rec.WSTurn = turn
	// The connection header only describes the first turn's metadata.
	rec.SetHeader(st.header, turn == 1)
	st.svc.Submit(rec)
}

// GetConfig handles GET /api/v1/admin/backups/request-archive
func (h *RequestArchiveHandler) GetConfig(c *gin.Context) {
	if h == nil || h.svc == nil {
		response.InternalError(c, "request archive is unavailable")
		return
	}
	ctx := c.Request.Context()
	cfg, err := h.svc.GetSettings(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"config":            cfg,
		"secret_configured": h.svc.SecretConfigured(ctx),
		"status":            h.svc.Status(),
	})
}

// UpdateConfig handles PUT /api/v1/admin/backups/request-archive
func (h *RequestArchiveHandler) UpdateConfig(c *gin.Context) {
	if h == nil || h.svc == nil {
		response.InternalError(c, "request archive is unavailable")
		return
	}
	var req service.RequestArchiveSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	cfg, err := h.svc.UpdateSettings(c.Request.Context(), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

// TestConnection handles POST /api/v1/admin/backups/request-archive/test
func (h *RequestArchiveHandler) TestConnection(c *gin.Context) {
	if h == nil || h.svc == nil {
		response.InternalError(c, "request archive is unavailable")
		return
	}
	var req service.RequestArchiveSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := h.svc.TestConnection(c.Request.Context(), req); err != nil {
		response.Success(c, gin.H{"ok": false, "message": err.Error()})
		return
	}
	response.Success(c, gin.H{"ok": true, "message": "connection successful"})
}
