package admin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
		response.Success(c, gin.H{
			"version": 1, "local_subscription_guard": true, "authority_id": id,
			"durable_pool_receipts": true, "relay_key_id": principal.KeyID,
		})
		return
	case adminaccess.AccountPoolReceiptPath:
		h.accountPoolReceipt(c)
		return
	}
	bodyHash := sha256.New()
	decoder := json.NewDecoder(io.TeeReader(http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10), bodyHash))
	decoder.DisallowUnknownFields()
	var batch service.AccountPoolBatch
	if err := decoder.Decode(&batch); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		response.ErrorFrom(c, service.ErrAccountPoolInvalid)
		return
	}

	if batch.DurableReceipt {
		batch.RequestSHA256 = hex.EncodeToString(bodyHash.Sum(nil))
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
	if batch.DurableReceipt {
		c.Header("Cache-Control", "no-store")
		response.Success(c, service.AccountPoolEvidence{
			AuthorityID: batch.AuthorityID, OperationKey: batch.OperationKey,
			RelayKeyID: principal.KeyID, RequestSHA256: batch.RequestSHA256, Status: service.AccountPoolOutcomeCommitted,
		})
		return
	}
	response.Success(c, data)
}

func (h *AccountHandler) AccountPoolRecovery(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	if adminaccess.RestrictedFromContext(ctx) != nil {
		response.ErrorFrom(c, service.ErrAccountPoolScopeDenied)
		return
	}
	headers := c.Request.Header.Values(adminaccess.RelayAuthorityHeader)
	if len(headers) != 1 {
		response.ErrorFrom(c, service.ErrAccountPoolInvalid)
		return
	}
	evidence := service.AccountPoolEvidence{
		AuthorityID: headers[0], OperationKey: c.Query("operation_key"),
		RelayKeyID: c.Query("relay_key_id"), RequestSHA256: c.Query("request_sha256"),
	}
	if !evidence.Valid() {
		response.ErrorFrom(c, service.ErrAccountPoolInvalid)
		return
	}
	api, ok := h.adminService.(service.AccountPoolRecoveryReader)
	if !ok {
		response.ErrorFrom(c, service.ErrAccountPoolUnavailable)
		return
	}
	found, err := api.LookupAccountPoolEvidence(ctx, evidence)
	if err != nil {
		accountPoolResponseError(c, err)
		return
	}
	c.Header(adminaccess.RelayAuthorityHeader, found.AuthorityID)
	response.Success(c, found)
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
	if infraerrors.Code(err) >= 500 && !errors.Is(err, service.ErrAccountPoolNotCommitted) {
		err = service.ErrAccountPoolUnavailable.WithCause(err)
	}
	if infraerrors.Code(err) == http.StatusForbidden {
		c.Set("admin_key_denial_reason", "account_pool_scope_denied")
	}
	response.ErrorFrom(c, err)
}
