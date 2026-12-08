package handler

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Fork-only (LichKing-2234/sub2api): request archive capture and admin settings.
//
// Middleware is mounted last in every gateway chain, after auth and after the
// body has been read by the earlier middlewares, so it sees the body exactly as
// the client sent it (before any handler rewrites) and knows the user and key.
// Responses WebSocket turns are archived per frame via requestArchiveWSTurn.

const requestArchiveWSContextKey = "fork_request_archive_ws"

// RequestArchiveHandler captures gateway requests and serves the archive settings.
type RequestArchiveHandler struct {
	svc *service.RequestArchiveService
}

// NewRequestArchiveHandler is the wire provider.
func NewRequestArchiveHandler(svc *service.RequestArchiveService) *RequestArchiveHandler {
	return &RequestArchiveHandler{svc: svc}
}

// Middleware archives the request of the chain it ends. A nil handler is a no-op.
func (h *RequestArchiveHandler) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) { h.around(c, c.Next) }
}

// Wrap archives one route handler; used where the middleware chain is pinned.
func (h *RequestArchiveHandler) Wrap(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) { h.around(c, func() { next(c) }) }
}

// WrapRoute wraps a route handler only when the route can carry an archivable
// request (POST/PUT/PATCH, or the Responses WebSocket GET); other routes are
// returned unchanged.
func (h *RequestArchiveHandler) WrapRoute(method, path string, next gin.HandlerFunc) gin.HandlerFunc {
	if requestArchiveMethodHasBody(method) || (method == http.MethodGet && strings.HasSuffix(path, "/responses")) {
		return h.Wrap(next)
	}
	return next
}

func (h *RequestArchiveHandler) around(c *gin.Context, next func()) {
	if h == nil || h.svc == nil || c == nil || c.Request == nil || !h.svc.Active() || c.IsAborted() {
		next()
		return
	}
	started := time.Now()
	if requestArchiveIsWebSocketUpgrade(c.Request) {
		c.Set(requestArchiveWSContextKey, h.newWSState(c))
		next()
		return
	}
	// Only requests that can carry a body are archived (GET /models and the like are not).
	if !requestArchiveMethodHasBody(c.Request.Method) {
		next()
		return
	}

	var body []byte
	if c.Request.Body != nil && c.Request.Body != http.NoBody {
		read, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
		if err != nil {
			// Same handling as the other body-reading gateway middlewares.
			if middleware2.RejectRequestBodyReadError(c, "handler.request_archive", err) {
				return
			}
			middleware2.AbortWithRequestBodyReadFailure(c, "handler.request_archive", err)
			return
		}
		requestmodel.ResetRequestBody(c.Request, read)
		body = read
	}

	rec := h.svc.Begin(body)
	if rec == nil {
		next()
		return
	}
	requestArchiveFillMeta(rec, c, "http")
	rec.SetHeader(c.Request.Header, true)
	defer func() {
		rec.Status = c.Writer.Status()
		rec.DurationMs = time.Since(started).Milliseconds()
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
	base   service.RequestArchiveRecord
	header http.Header

	mu   sync.Mutex
	seen map[int]struct{}
}

func (h *RequestArchiveHandler) newWSState(c *gin.Context) *requestArchiveWSState {
	st := &requestArchiveWSState{svc: h.svc, header: c.Request.Header.Clone(), seen: map[int]struct{}{}}
	requestArchiveFillMeta(&st.base, c, "ws")
	return st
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
