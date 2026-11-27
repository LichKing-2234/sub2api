package admin

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// quotaFilterCapturingAdminService records the quota filter that reaches
// ListAccounts through the context. These tests guard the fork-only wiring:
// if an upstream rebase moves an endpoint to another list path, the filter
// would be dropped silently and these assertions fail instead.
type quotaFilterCapturingAdminService struct {
	*stubAdminService
	listFilters []*service.AccountListQuotaFilter
}

func (s *quotaFilterCapturingAdminService) ListAccounts(ctx context.Context, page, pageSize int, platform, accountType, status, search string, groupID int64, privacyMode string, sortBy, sortOrder string) ([]service.Account, int64, error) {
	if filter, ok := service.AccountListQuotaFilterFromContext(ctx); ok {
		s.listFilters = append(s.listFilters, &filter)
	} else {
		s.listFilters = append(s.listFilters, nil)
	}
	return s.stubAdminService.ListAccounts(ctx, page, pageSize, platform, accountType, status, search, groupID, privacyMode, sortBy, sortOrder)
}

func setupQuotaFilterWiringRouter() (*gin.Engine, *quotaFilterCapturingAdminService) {
	gin.SetMode(gin.TestMode)
	svc := &quotaFilterCapturingAdminService{stubAdminService: newStubAdminService()}
	h := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/accounts", h.List)
	router.GET("/api/v1/admin/accounts/upstream-billing-rates", h.GetUpstreamBillingRates)
	router.GET("/api/v1/admin/accounts/data", h.ExportData)
	router.POST("/api/v1/admin/accounts/bulk-update", h.BulkUpdate)
	return router, svc
}

func TestAccountListQuotaFilterReachesListAccounts(t *testing.T) {
	const query = "?platform=openai&reset_credits_min=1&quota_7d_remaining_max=20&reset_7d_days_min=3"
	for _, path := range []string{
		"/api/v1/admin/accounts",
		"/api/v1/admin/accounts/upstream-billing-rates",
		"/api/v1/admin/accounts/data",
	} {
		t.Run(path, func(t *testing.T) {
			router, svc := setupQuotaFilterWiringRouter()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+query, nil))

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.NotEmpty(t, svc.listFilters, "endpoint must list accounts through AdminService.ListAccounts")
			for _, filter := range svc.listFilters {
				require.NotNil(t, filter, "quota filter must reach ListAccounts")
				require.Equal(t, 1, *filter.ResetCreditsMin)
				require.Equal(t, 20.0, *filter.Remaining7dMax)
				require.Equal(t, 3.0, *filter.Reset7dInDaysMin)
			}
		})
	}
}

func TestAccountListQuotaFilterRejectsInvalidQuery(t *testing.T) {
	router, svc := setupQuotaFilterWiringRouter()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?reset_7d_days_min=5&reset_7d_days_max=2", nil))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Empty(t, svc.listFilters)
}

func TestBulkUpdateForwardsQuotaFilter(t *testing.T) {
	router, svc := setupQuotaFilterWiringRouter()
	body := `{"filters":{"platform":"openai","reset_credits_min":2,"reset_7d_days_max":4.5},"priority":7}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	input := svc.lastBulkUpdateAccountInput
	require.NotNil(t, input)
	require.NotNil(t, input.Filters)
	require.Equal(t, 2, *input.Filters.Quota.ResetCreditsMin)
	require.Equal(t, 4.5, *input.Filters.Quota.Reset7dInDaysMax)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update",
		bytes.NewBufferString(`{"filters":{"reset_credits_min":3,"reset_credits_max":1},"priority":7}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
