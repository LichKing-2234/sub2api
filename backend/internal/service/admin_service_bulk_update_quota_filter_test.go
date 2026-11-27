//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

// accountRepoStubCapturingQuotaFilter records the quota filter that reaches the
// repository through the context while resolving filter-targeted bulk updates.
type accountRepoStubCapturingQuotaFilter struct {
	*accountRepoStubForBulkUpdate
	listQuotaFilters []*AccountListQuotaFilter
}

func (s *accountRepoStubCapturingQuotaFilter) ListWithFilters(ctx context.Context, params pagination.PaginationParams, platform, accountType, status, search string, groupID int64, privacyMode string) ([]Account, *pagination.PaginationResult, error) {
	if filter, ok := AccountListQuotaFilterFromContext(ctx); ok {
		s.listQuotaFilters = append(s.listQuotaFilters, &filter)
	} else {
		s.listQuotaFilters = append(s.listQuotaFilters, nil)
	}
	return s.accountRepoStubForBulkUpdate.ListWithFilters(ctx, params, platform, accountType, status, search, groupID, privacyMode)
}

func TestAdminServiceBulkUpdateAccounts_FilterTargetsHonorQuotaFilter(t *testing.T) {
	repo := &accountRepoStubCapturingQuotaFilter{accountRepoStubForBulkUpdate: &accountRepoStubForBulkUpdate{
		listData:   []Account{{ID: 7}},
		listResult: &pagination.PaginationResult{Total: 1},
	}}
	svc := &adminServiceImpl{accountRepo: repo}
	minCredits := 2
	schedulable := true

	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		Schedulable: &schedulable,
		Filters: &BulkUpdateAccountFilters{
			Platform: PlatformOpenAI,
			Quota:    AccountListQuotaFilter{ResetCreditsMin: &minCredits},
		},
	})
	require.NoError(t, err)
	require.NotEmpty(t, repo.listQuotaFilters)
	for _, filter := range repo.listQuotaFilters {
		require.NotNil(t, filter, "quota filter must reach the repository list query")
		require.Equal(t, 2, *filter.ResetCreditsMin)
	}
	require.Equal(t, []int64{7}, repo.bulkUpdateIDs)
}

func TestAdminServiceBulkUpdateAccounts_RejectsInvalidQuotaFilter(t *testing.T) {
	repo := &accountRepoStubCapturingQuotaFilter{accountRepoStubForBulkUpdate: &accountRepoStubForBulkUpdate{}}
	svc := &adminServiceImpl{accountRepo: repo}
	minCredits, maxCredits := 3, 1
	schedulable := true

	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		Schedulable: &schedulable,
		Filters: &BulkUpdateAccountFilters{
			Quota: AccountListQuotaFilter{ResetCreditsMin: &minCredits, ResetCreditsMax: &maxCredits},
		},
	})
	require.Error(t, err)
	require.Empty(t, repo.listQuotaFilters)
	require.Zero(t, repo.bulkUpdateCalls)
}
