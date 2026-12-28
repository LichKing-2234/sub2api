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
	switch c.FullPath() {
	case adminaccess.AccountPoolCapabilityPath:
		authority, ok := h.adminService.(service.AccountPoolAuthority)
		if !ok {
			response.ErrorFrom(c, service.ErrAccountPoolUnavailable)
			return
		}
		id, err := authority.AccountPoolAuthorityID(ctx)
		if err != nil {
			accountPoolResponseError(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Header(adminaccess.RelayAuthorityHeader, id)
		response.Success(c, gin.H{"version": 1, "local_subscription_guard": true, "authority_id": id})
		return
	case adminaccess.AccountPoolReceiptPath:
		h.accountPoolReceipt(c)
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
		accountPoolResponseError(c, err)
		return
	}
	data := gin.H{"operation_key": batch.OperationKey}
	if batch.AuthorityID != "" {
		c.Header(adminaccess.RelayAuthorityHeader, batch.AuthorityID)
		data["authority_id"] = batch.AuthorityID
	}
	response.Success(c, data)
}

func (h *AccountHandler) accountPoolReceipt(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	headers := c.Request.Header.Values(adminaccess.RelayAuthorityHeader)
	if len(headers) != 1 || !service.ValidRelayAuthorityID(headers[0]) {
		response.ErrorFrom(c, service.ErrAccountPoolInvalid)
		return
	}
	api, ok := h.adminService.(service.AccountPoolAuthority)
	if !ok {
		response.ErrorFrom(c, service.ErrAccountPoolUnavailable)
		return
	}
	id, operationKey := headers[0], c.Param("operation_key")
	if err := api.LookupAccountPoolReceipt(c.Request.Context(), id, operationKey); err != nil {
		accountPoolResponseError(c, err)
		return
	}
	c.Header(adminaccess.RelayAuthorityHeader, id)
	response.Success(c, gin.H{"operation_key": operationKey, "authority_id": id, "status": "committed"})
}

func accountPoolResponseError(c *gin.Context, err error) {
	if infraerrors.Code(err) >= 500 {
		err = service.ErrAccountPoolUnavailable.WithCause(err)
	}
	if infraerrors.Code(err) == http.StatusForbidden {
		c.Set("admin_key_denial_reason", "account_pool_scope_denied")
	}
	response.ErrorFrom(c, err)
}
