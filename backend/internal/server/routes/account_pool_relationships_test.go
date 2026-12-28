//go:build unit

package routes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const testRelayAuthority = "492ee181-7f74-437c-8248-37260cea918e"

type accountPoolRouteAPI struct {
	service.AdminService
	calls       int
	legacyCalls int
}

func (api *accountPoolRouteAPI) CommitAccountPoolRelationships(ctx context.Context, batch service.AccountPoolBatch) error {
	if err := batch.Normalize(); err != nil {
		return err
	}
	api.calls++
	switch batch.OperationKey {
	case "stale":
		return service.ErrAccountPoolStale
	case "active-subscriptions":
		return service.ErrAccountPoolActiveSubscriptions
	case "conflict":
		return service.ErrAccountPoolConflict
	case "denied":
		return service.ErrAccountPoolScopeDenied
	case "unavailable":
		return errors.New("private database details")
	case "not-committed":
		return service.ErrAccountPoolNotCommitted.WithMetadata(service.AccountPoolEvidence{
			AuthorityID: batch.AuthorityID, OperationKey: batch.OperationKey,
			RelayKeyID: adminaccess.FromContext(ctx).KeyID, RequestSHA256: batch.RequestSHA256, Status: service.AccountPoolOutcomeNotCommitted,
		}.Metadata())
	default:
		return nil
	}
}

func (api *accountPoolRouteAPI) UpdateAccount(_ context.Context, id int64, _ *service.UpdateAccountInput) (*service.Account, error) {
	api.legacyCalls++
	return &service.Account{ID: id}, nil
}

func (*accountPoolRouteAPI) AccountPoolAuthorityID(context.Context) (string, error) {
	return testRelayAuthority, nil
}

func (*accountPoolRouteAPI) WithAccountPoolAuthorityRead(ctx context.Context, expected string, run func(context.Context, string)) error {
	if expected != testRelayAuthority {
		return service.ErrAccountPoolAuthorityMismatch
	}
	run(ctx, expected)
	return nil
}

func (*accountPoolRouteAPI) LookupAccountPoolReceipt(_ context.Context, authorityID, operationKey string) error {
	if authorityID != testRelayAuthority {
		return service.ErrAccountPoolAuthorityMismatch
	}
	if operationKey != "op" {
		return service.ErrAccountPoolReceiptUnknown
	}
	return nil
}

func (*accountPoolRouteAPI) ListAccounts(context.Context, int, int, string, string, string, string, int64, string, string, string) ([]service.Account, int64, error) {
	return nil, 0, nil
}

func (*accountPoolRouteAPI) GetAllGroups(context.Context) ([]service.Group, error) {
	return nil, nil
}

func (*accountPoolRouteAPI) ListGroups(context.Context, int, int, string, string, string, *bool, string, string) ([]service.Group, int64, error) {
	return nil, 0, nil
}

func (*accountPoolRouteAPI) ListUsers(context.Context, int, int, service.UserListFilters, string, string) ([]service.User, int64, error) {
	return nil, 0, nil
}

func (*accountPoolRouteAPI) LookupAccountPoolEvidence(_ context.Context, evidence service.AccountPoolEvidence) (service.AccountPoolEvidence, error) {
	if evidence.AuthorityID != testRelayAuthority {
		return service.AccountPoolEvidence{}, service.ErrAccountPoolAuthorityMismatch
	}
	if evidence.OperationKey != "op" {
		return service.AccountPoolEvidence{}, service.ErrAccountPoolReceiptUnknown
	}
	evidence.Status = service.AccountPoolOutcomeCommitted
	return evidence, nil
}

func TestAccountPoolRoutesAndExistingAdminUpdate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	keys := &scopedRouteKeys{}
	settings := service.NewSettingService(nil, nil)
	settings.SetScopedAdminKeyRepository(keys)
	users := service.NewUserService(&scopedRouteUsers{}, nil, nil, nil)
	auth := middleware.NewAdminAuthMiddleware(nil, users, settings, nil)
	api := &accountPoolRouteAPI{}
	h := adminhandler.NewAccountHandler(api, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	pass := func(c *gin.Context) { c.Next() }
	// Exercise the normal restricted-key authentication path. Inject a
	// successfully authenticated browser administrator for legacy routing.
	registerAuth := middleware.AdminAuthMiddleware(func(c *gin.Context) {
		if c.GetHeader("Authorization") == "Bearer test-admin" {
			c.Next()
			return
		}
		auth(c)
	})
	RegisterAdminRoutes(router.Group("/api/v1"), &handler.Handlers{Admin: &handler.AdminHandlers{
		Account: h,
		Group:   adminhandler.NewGroupHandler(api, nil, nil),
		User:    adminhandler.NewUserHandler(api, nil, nil, nil, nil, nil, nil),
	}},
		registerAuth, middleware.AuditLogMiddleware(pass), middleware.StepUpAuthMiddleware(pass), nil, nil)

	request := func(method, path, body, key string, authority ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if key == "browser" {
			req.Header.Set("Authorization", "Bearer test-admin")
		} else if key != "" {
			req.Header.Set("x-api-key", key)
		}
		for _, value := range authority {
			req.Header.Add(adminaccess.RelayAuthorityHeader, value)
		}
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	const valid = `{"operation_key":"op","platform":"openai","accounts":[{"account_id":65,"required_group_id":1,"expected":[],"edits":[{"group_id":2,"priority":7}]}]}`
	var poolKey, poolKeyID string
	for _, permission := range []string{"accounts.groups", adminaccess.AccountPoolWrite} {
		policy := adminaccess.Policy{Rules: []adminaccess.Rule{{
			Permissions: []string{permission}, GroupIDs: []int64{1, 2}, AccountTypes: []string{"apikey"}, Platforms: []string{"openai"},
		}}}
		key, item, err := settings.CreateScopedAdminKey(context.Background(), service.ScopedAdminKeyInput{Name: "Pool test", Enabled: true, Policy: policy}, 9)
		require.NoError(t, err)
		capability := request(http.MethodGet, adminaccess.AccountPoolCapabilityPath, "", key)
		batch := request(http.MethodPost, adminaccess.AccountPoolBatchPath, valid, key)
		if permission == "accounts.groups" {
			require.Equal(t, http.StatusForbidden, capability.Code)
			require.Equal(t, http.StatusForbidden, batch.Code)
			require.Contains(t, batch.Body.String(), `"reason":"ACCOUNT_POOL_SCOPE_DENIED"`)
			require.Zero(t, api.calls)
			require.Equal(t, http.StatusForbidden, request(http.MethodGet, strings.Replace(adminaccess.AccountPoolReceiptPath, ":operation_key", "op", 1), "", key, testRelayAuthority).Code)
			continue
		}
		poolKey, poolKeyID = key, item.ID
		require.Equal(t, http.StatusOK, capability.Code)
		require.Equal(t, testRelayAuthority, capability.Header().Get(adminaccess.RelayAuthorityHeader))
		require.JSONEq(t, `{"code":0,"message":"success","data":{"version":1,"local_subscription_guard":true,"authority_id":"`+testRelayAuthority+`","durable_pool_receipts":true,"relay_key_id":"`+poolKeyID+`"}}`, capability.Body.String())
		require.Equal(t, http.StatusOK, batch.Code)
		require.JSONEq(t, `{"code":0,"message":"success","data":{"operation_key":"op"}}`, batch.Body.String())
		require.Equal(t, 1, api.calls, "capability cannot invoke a write")
		rejectedLegacy := request(http.MethodPut, "/api/v1/admin/accounts/65", `{"group_ids":[1,2]}`, key)
		require.Equal(t, http.StatusForbidden, rejectedLegacy.Code)
		for _, body := range []string{
			strings.Replace(valid, `,"priority":7`, "", 1),
			strings.Replace(valid, `"priority":7`, `"priority":2147483648`, 1),
			strings.Replace(valid, `"priority":7`, `"priority":3.14`, 1),
			strings.Replace(valid, `"group_id":2`, `"group_id":2,"credentials":{}`, 1),
			strings.Replace(valid, `"expected":[]`, `"expected":[{"group_id":3,"priority":9}]`, 1),
			strings.Replace(valid, `"expected":[]`, `"expected":null`, 1),
			strings.Replace(valid, `"expected":[]`, `"expected":[{"group_id":2,"priority":null}]`, 1),
			strings.Replace(valid, `"edits":[{"group_id":2,"priority":7}]`, `"edits":[{"group_id":2,"priority":7},{"group_id":2,"priority":8}]`, 1),
			strings.Replace(valid, `"operation_key":`, `"actor":"staff","operation_key":`, 1),
			strings.Replace(valid, `"operation_key":`, `"expected_pool_counts":[{"group_id":2,"account_count":1}],"operation_key":`, 1),
			`{"operation_key":"op","platform":"openai","expected_pool_counts":[{"group_id":2}],"accounts":[{"account_id":65,"required_group_id":1,"expected":[{"group_id":2,"priority":7}],"edits":[{"group_id":2,"priority":null}]}]}`,
			valid + `{}`,
		} {
			w := request(http.MethodPost, adminaccess.AccountPoolBatchPath, body, key)
			require.Equal(t, http.StatusUnprocessableEntity, w.Code, body)
			require.Contains(t, w.Body.String(), `"reason":"ACCOUNT_POOL_INVALID"`)
		}
		require.Equal(t, 1, api.calls)
		for _, tc := range []struct {
			key, reason string
			status      int
		}{
			{"stale", "ACCOUNT_POOL_STALE", http.StatusConflict},
			{"active-subscriptions", "ACCOUNT_POOL_ACTIVE_SUBSCRIPTIONS", http.StatusConflict},
			{"conflict", "ACCOUNT_POOL_OPERATION_CONFLICT", http.StatusConflict},
			{"denied", "ACCOUNT_POOL_SCOPE_DENIED", http.StatusForbidden},
			{"unavailable", "ACCOUNT_POOL_UNAVAILABLE", http.StatusServiceUnavailable},
		} {
			w := request(http.MethodPost, adminaccess.AccountPoolBatchPath, strings.Replace(valid, `"op"`, `"`+tc.key+`"`, 1), key)
			require.Equal(t, tc.status, w.Code)
			require.Contains(t, w.Body.String(), tc.reason)
			require.NotContains(t, w.Body.String(), "private database details")
		}
	}
	bound := strings.Replace(valid, `"operation_key":`, `"authority_id":"`+testRelayAuthority+`","operation_key":`, 1)
	submitted := request(http.MethodPost, adminaccess.AccountPoolBatchPath, bound, poolKey)
	require.Equal(t, http.StatusOK, submitted.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"operation_key":"op","authority_id":"`+testRelayAuthority+`"}}`, submitted.Body.String())

	durable := strings.Replace(bound, `"operation_key":`, `"durable_receipt":true,"operation_key":`, 1) + "\n"
	durableResponse := request(http.MethodPost, adminaccess.AccountPoolBatchPath, durable, poolKey)
	require.Equal(t, http.StatusOK, durableResponse.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"operation_key":"op","authority_id":"`+testRelayAuthority+`","relay_key_id":"`+poolKeyID+`","request_sha256":"`+service.HashIdempotencyKey(durable)+`","status":"committed"}}`, durableResponse.Body.String())
	busy := strings.Replace(durable, `"op"`, `"not-committed"`, 1)
	negative := request(http.MethodPost, adminaccess.AccountPoolBatchPath, busy, poolKey)
	require.Equal(t, http.StatusServiceUnavailable, negative.Code)
	require.Contains(t, negative.Body.String(), `"reason":"ACCOUNT_POOL_NOT_COMMITTED"`)
	require.Contains(t, negative.Body.String(), `"request_sha256":"`+service.HashIdempotencyKey(busy)+`"`)
	require.Contains(t, negative.Body.String(), `"status":"not_committed"`)
	require.Contains(t, negative.Body.String(), `"relay_key_id":"`+poolKeyID+`"`)

	recoveryPath := adminaccess.AccountPoolRecoveryPath + "?operation_key=op&relay_key_id=" + poolKeyID + "&request_sha256=" + service.HashIdempotencyKey(durable)
	recovery := request(http.MethodGet, recoveryPath, "", "browser", testRelayAuthority)
	require.Equal(t, http.StatusOK, recovery.Code)
	require.JSONEq(t, durableResponse.Body.String(), recovery.Body.String())
	require.Equal(t, testRelayAuthority, recovery.Header().Get(adminaccess.RelayAuthorityHeader))
	require.Equal(t, http.StatusForbidden, request(http.MethodGet, recoveryPath, "", poolKey, testRelayAuthority).Code)
	require.Equal(t, http.StatusUnprocessableEntity, request(http.MethodGet, recoveryPath, "", "browser").Code)

	calls := api.calls
	receiptPath := strings.Replace(adminaccess.AccountPoolReceiptPath, ":operation_key", "op", 1)
	receipt := request(http.MethodGet, receiptPath, "", poolKey, testRelayAuthority)
	require.Equal(t, http.StatusOK, receipt.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"operation_key":"op","authority_id":"`+testRelayAuthority+`","status":"committed"}}`, receipt.Body.String())
	require.Equal(t, testRelayAuthority, receipt.Header().Get(adminaccess.RelayAuthorityHeader))
	unknown := request(http.MethodGet, strings.Replace(adminaccess.AccountPoolReceiptPath, ":operation_key", "unknown", 1), "", poolKey, testRelayAuthority)
	require.Equal(t, http.StatusNotFound, unknown.Code)
	require.Contains(t, unknown.Body.String(), `"reason":"ACCOUNT_POOL_RECEIPT_UNKNOWN"`)
	require.Equal(t, http.StatusUnprocessableEntity, request(http.MethodGet, receiptPath, "", poolKey).Code)
	require.Equal(t, http.StatusForbidden, request(http.MethodGet, receiptPath, "", "browser", testRelayAuthority).Code)
	require.Equal(t, calls, api.calls, "receipt lookup cannot invoke a write")

	for _, path := range []string{"/api/v1/admin/accounts?platform=openai", "/api/v1/admin/groups?page=2&page_size=200", "/api/v1/admin/groups/all", "/api/v1/admin/users?include_subscriptions=true"} {
		legacy := request(http.MethodGet, path, "", "browser")
		require.Equal(t, http.StatusOK, legacy.Code, path)
		require.Empty(t, legacy.Header().Get(adminaccess.RelayAuthorityHeader), path)

		read := request(http.MethodGet, path, "", "browser", testRelayAuthority)
		require.Equal(t, http.StatusOK, read.Code, path)
		require.Equal(t, testRelayAuthority, read.Header().Get(adminaccess.RelayAuthorityHeader), path)
		require.JSONEq(t, legacy.Body.String(), read.Body.String(), path)

		wrong := request(http.MethodGet, path, "", "browser", "b720e390-7704-4831-a091-546725eeb85c")
		require.Equal(t, http.StatusConflict, wrong.Code, path)
		require.Empty(t, wrong.Header().Get(adminaccess.RelayAuthorityHeader), path)
		require.Contains(t, wrong.Body.String(), `"reason":"ACCOUNT_POOL_AUTHORITY_MISMATCH"`, path)
	}

	require.Zero(t, api.legacyCalls)
	require.Equal(t, http.StatusUnauthorized, request(http.MethodPost, adminaccess.AccountPoolBatchPath, valid, "").Code)
	require.Equal(t, http.StatusForbidden, request(http.MethodPost, adminaccess.AccountPoolBatchPath, valid, "browser").Code)
	require.Equal(t, http.StatusOK, request(http.MethodPut, "/api/v1/admin/accounts/65", `{"group_ids":[1,2]}`, "browser").Code)
	require.Equal(t, 1, api.legacyCalls)
}
