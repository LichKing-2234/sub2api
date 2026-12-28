package admin

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// AccountPoolAuthorityRead pins the authoritative admin read and its source
// check to one database transaction. Requests without the header keep their
// original behavior.
func (h *AccountHandler) AccountPoolAuthorityRead(c *gin.Context) {
	headers := c.Request.Header.Values(adminaccess.RelayAuthorityHeader)
	if c.Request.Method != http.MethodGet || len(headers) == 0 {
		return
	}
	switch c.FullPath() {
	case "/api/v1/admin/groups", "/api/v1/admin/groups/all", "/api/v1/admin/accounts", "/api/v1/admin/users":
	default:
		return
	}

	c.Header("Cache-Control", "no-store")
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		c.Abort()
		response.ErrorFrom(c, service.ErrAccountPoolScopeDenied)
		return
	}
	if len(headers) != 1 || !service.ValidRelayAuthorityID(headers[0]) {
		c.Abort()
		response.ErrorFrom(c, service.ErrAccountPoolInvalid)
		return
	}
	api, ok := h.adminService.(service.AccountPoolAuthority)
	if !ok {
		c.Abort()
		response.ErrorFrom(c, service.ErrAccountPoolUnavailable)
		return
	}
	request := c.Request
	err := api.WithAccountPoolAuthorityRead(request.Context(), headers[0], func(ctx context.Context, id string) {
		c.Request = request.WithContext(ctx)
		defer func() { c.Request = request }()
		c.Header(adminaccess.RelayAuthorityHeader, id)
		c.Next()
	})
	if err != nil {
		c.Abort()
		accountPoolResponseError(c, err)
	}
}
