package admin

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *AccountHandler) AccountPoolRelationships(c *gin.Context) {
	ctx := c.Request.Context()
	principal := adminaccess.RestrictedFromContext(ctx)
	if principal == nil || !adminaccess.RouteAllowed(principal.Policy, c.Request.Method, c.FullPath()) {
		response.ErrorFrom(c, service.ErrAccountPoolScopeDenied)
		return
	}
	api, ok := h.adminService.(service.ScopedAccountPool)
	if !ok {
		response.ErrorFrom(c, service.ErrAccountPoolUnavailable)
		return
	}
	if c.Request.Method == http.MethodGet {
		response.Success(c, gin.H{"version": 1, "local_subscription_guard": true})
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10))
	decoder.DisallowUnknownFields()
	var batch service.AccountPoolBatch
	if err := decoder.Decode(&batch); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		response.ErrorFrom(c, service.ErrAccountPoolInvalid)
		return
	}

	if len(batch.OperationKey) > 0 && len(batch.OperationKey) <= 128 {
		c.Set("admin_key_operation_key_hash", service.HashIdempotencyKey(batch.OperationKey))
	}
	if err := api.CommitAccountPoolRelationships(ctx, batch); err != nil {
		if infraerrors.Code(err) >= 500 {
			err = service.ErrAccountPoolUnavailable.WithCause(err)
		}
		if infraerrors.Code(err) == http.StatusForbidden {
			c.Set("admin_key_denial_reason", "account_pool_scope_denied")
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"operation_key": batch.OperationKey})
}
