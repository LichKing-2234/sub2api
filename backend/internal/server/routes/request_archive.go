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
// registered after this call (router.go calls it right before registerRoutes);
// the middleware itself skips the panel APIs under /api/v1/ and keeps only
// requests that an API key authenticated. It also registers the three admin
// settings endpoints.
func RegisterRequestArchive(
	r *gin.Engine,
	h *handler.Handlers,
	adminAuth middleware.AdminAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
	stepUpAuth middleware.StepUpAuthMiddleware,
	settingService *service.SettingService,
) {
	var svc *service.RequestArchiveService
	if h != nil && h.Admin != nil && h.Admin.Backup != nil {
		svc = h.Admin.Backup.RequestArchiveService()
	}
	archive := handler.NewRequestArchiveHandler(svc)
	r.Use(archive.Middleware())

	// Same chain as the admin route group, minus the panel rate limiter (admins
	// are exempt from it by default and these endpoints are admin-only).
	settings := r.Group("/api/v1/admin/backups/request-archive")
	settings.Use(gin.HandlerFunc(adminAuth))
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
