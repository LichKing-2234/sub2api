package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/requestarchive"
	"github.com/gin-gonic/gin"
)

// RegisterRequestArchive (fork-only, LichKing-2234/sub2api) installs the request
// archive tap as an engine-level middleware. router.go calls it before any route
// is registered, because r.Use only applies to routes registered afterwards.
// The tap is inert unless GATEWAY_REQUEST_ARCHIVE_URL is set.
func RegisterRequestArchive(r *gin.Engine) {
	if tap := requestarchive.Default(); tap != nil {
		r.Use(handler.RequestArchiveMiddleware(tap))
	}
}
