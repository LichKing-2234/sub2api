package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// RegisterRequestArchive (fork-only, LichKing-2234/sub2api) attaches the request
// archive with one call from router.go, so upstream route files stay untouched.
//
// It installs the engine-level capture middleware, which applies to every route
// registered after this call (gateway, Kiro, payment, pages); the middleware
// itself skips the panel APIs under /api/v1/ and keeps only requests that an
// API key authenticated. It also registers the three admin settings endpoints
// with the same middleware chain as the admin route group.
func RegisterRequestArchive(
	r *gin.Engine,
	v1 *gin.RouterGroup,
	h *handler.Handlers,
	adminAuth middleware.AdminAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
	stepUpAuth middleware.StepUpAuthMiddleware,
	settingService *service.SettingService,
	panelRateLimiter *middleware.PanelRateLimiter,
) {
	var svc *service.RequestArchiveService
	if h != nil && h.Admin != nil && h.Admin.Backup != nil {
		svc = h.Admin.Backup.RequestArchiveService()
	}
	archive := handler.NewRequestArchiveHandler(svc)
	r.Use(archive.Middleware())

	settings := v1.Group("/admin/backups/request-archive")
	settings.Use(gin.HandlerFunc(adminAuth))
	if panelRateLimiter != nil {
		settings.Use(panelRateLimiter.Global())
	}
	settings.Use(gin.HandlerFunc(auditLog))
	settings.Use(middleware.AdminComplianceGuard(settingService))
	if h != nil && h.Admin != nil && h.Admin.Account != nil {
		settings.Use(h.Admin.Account.ScopedAdminKeyAccounts)
	}
	settings.GET("", archive.GetConfig)
	// Changing the target can send archived requests to another account: step-up 2FA.
	settings.PUT("", gin.HandlerFunc(stepUpAuth), archive.UpdateConfig)
	settings.POST("/test", archive.TestConnection)
}
