package admin

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func quotaFilterTestContext(rawQuery string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/v1/admin/accounts?"+rawQuery, nil)
	return c
}

func TestParseAccountListQuotaFilter(t *testing.T) {
	filter, err := parseAccountListQuotaFilter(quotaFilterTestContext(""))
	require.NoError(t, err)
	require.False(t, filter.Active())

	filter, err = parseAccountListQuotaFilter(quotaFilterTestContext(
		"reset_credits_min=1&reset_credits_max=&quota_7d_remaining_max=20.5&reset_7d_days_min=3&reset_7d_days_max=6",
	))
	require.NoError(t, err)
	require.Equal(t, 1, *filter.ResetCreditsMin)
	require.Nil(t, filter.ResetCreditsMax)
	require.Nil(t, filter.Remaining7dMin)
	require.Equal(t, 20.5, *filter.Remaining7dMax)
	require.Equal(t, 3.0, *filter.Reset7dInDaysMin)
	require.Equal(t, 6.0, *filter.Reset7dInDaysMax)

	for _, rawQuery := range []string{
		"reset_credits_min=1.5",
		"reset_credits_min=abc",
		"quota_7d_remaining_min=101",
		"reset_7d_days_min=5&reset_7d_days_max=2",
		"reset_7d_days_max=NaN",
	} {
		_, err := parseAccountListQuotaFilter(quotaFilterTestContext(rawQuery))
		require.Error(t, err, rawQuery)
	}
}

func TestBulkUpdateAccountFilters_DecodesQuotaBounds(t *testing.T) {
	var filters BulkUpdateAccountFilters
	require.NoError(t, json.Unmarshal([]byte(`{"platform":"openai","reset_credits_min":1,"quota_7d_remaining_max":30,"reset_7d_days_min":2.5}`), &filters))

	converted := toServiceBulkUpdateAccountFilters(&filters)
	require.Equal(t, "openai", converted.Platform)
	require.Equal(t, 1, *converted.Quota.ResetCreditsMin)
	require.Equal(t, 30.0, *converted.Quota.Remaining7dMax)
	require.Equal(t, 2.5, *converted.Quota.Reset7dInDaysMin)
	require.Nil(t, converted.Quota.Reset7dInDaysMax)
}
