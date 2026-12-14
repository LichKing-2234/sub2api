//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func quotaFilterInt(v int) *int           { return &v }
func quotaFilterFloat(v float64) *float64 { return &v }

func resetCreditSnapshot(count int, expiresAt ...string) map[string]any {
	credits := make([]any, 0, len(expiresAt))
	for _, value := range expiresAt {
		credits = append(credits, map[string]any{"expires_at": value})
	}
	return map[string]any{"available_count": count, "credits": credits}
}

func TestAccountListQuotaFilter_Integration(t *testing.T) {
	now := time.Now().UTC()
	future := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	past := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }

	fixtures := []struct {
		name  string
		extra map[string]any
	}{
		{"no-quota-data", nil},
		{"cards-2-weekly-low", map[string]any{
			"codex_reset_credit_snapshot": resetCreditSnapshot(2, future(48*time.Hour), future(96*time.Hour)),
			"codex_7d_used_percent":       90.0,
			"codex_7d_reset_at":           future(5 * 24 * time.Hour),
		}},
		{"cards-1-of-2-expired", map[string]any{
			"codex_reset_credit_snapshot": resetCreditSnapshot(2, past(time.Hour), future(24*time.Hour)),
			"codex_7d_used_percent":       40.0,
			"codex_7d_reset_at":           future(36 * time.Hour),
		}},
		{"cards-0-window-expired", map[string]any{
			"codex_reset_credit_snapshot": resetCreditSnapshot(0),
			"codex_7d_used_percent":       100.0,
			"codex_7d_reset_at":           past(time.Hour),
		}},
		{"cards-unparseable-expiry", map[string]any{
			// Unparseable expirations are kept, and the malformed reset time must
			// not break the query.
			"codex_reset_credit_snapshot": resetCreditSnapshot(1, "not-a-time"),
			"codex_7d_used_percent":       "25",
			"codex_7d_reset_at":           "garbage",
		}},
	}

	tests := []struct {
		name   string
		filter service.AccountListQuotaFilter
		want   []string
	}{
		{
			name:   "inactive filter returns every account",
			filter: service.AccountListQuotaFilter{},
			want:   []string{"no-quota-data", "cards-2-weekly-low", "cards-1-of-2-expired", "cards-0-window-expired", "cards-unparseable-expiry"},
		},
		{
			name:   "reset credits at least 2 ignores expired cards",
			filter: service.AccountListQuotaFilter{ResetCreditsMin: quotaFilterInt(2)},
			want:   []string{"cards-2-weekly-low"},
		},
		{
			name:   "reset credits exactly 1",
			filter: service.AccountListQuotaFilter{ResetCreditsMin: quotaFilterInt(1), ResetCreditsMax: quotaFilterInt(1)},
			want:   []string{"cards-1-of-2-expired", "cards-unparseable-expiry"},
		},
		{
			name:   "reset credits 0 excludes accounts never queried",
			filter: service.AccountListQuotaFilter{ResetCreditsMax: quotaFilterInt(0)},
			want:   []string{"cards-0-window-expired"},
		},
		{
			name:   "7d remaining at most 20 percent",
			filter: service.AccountListQuotaFilter{Remaining7dMax: quotaFilterFloat(20)},
			want:   []string{"cards-2-weekly-low"},
		},
		{
			name:   "expired 7d window counts as fully remaining",
			filter: service.AccountListQuotaFilter{Remaining7dMin: quotaFilterFloat(100)},
			want:   []string{"cards-0-window-expired"},
		},
		{
			name:   "7d remaining reads numeric strings",
			filter: service.AccountListQuotaFilter{Remaining7dMin: quotaFilterFloat(70), Remaining7dMax: quotaFilterFloat(80)},
			want:   []string{"cards-unparseable-expiry"},
		},
		{
			name:   "7d reset within 2 days",
			filter: service.AccountListQuotaFilter{Reset7dInDaysMax: quotaFilterFloat(2)},
			want:   []string{"cards-1-of-2-expired"},
		},
		{
			name:   "7d reset in at least 3 days",
			filter: service.AccountListQuotaFilter{Reset7dInDaysMin: quotaFilterFloat(3)},
			want:   []string{"cards-2-weekly-low"},
		},
		{
			name: "bounds combine with AND",
			filter: service.AccountListQuotaFilter{
				ResetCreditsMin:  quotaFilterInt(1),
				Remaining7dMax:   quotaFilterFloat(60),
				Reset7dInDaysMin: quotaFilterFloat(1),
			},
			want: []string{"cards-2-weekly-low", "cards-1-of-2-expired"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx := testEntTx(t)
			client := tx.Client()
			repo := newAccountRepositoryWithSQL(client, tx, nil)
			for _, fixture := range fixtures {
				mustCreateAccount(t, client, &service.Account{
					Name:     fixture.name,
					Platform: service.PlatformOpenAI,
					Type:     service.AccountTypeOAuth,
					Extra:    fixture.extra,
				})
			}

			ctx := service.WithAccountListQuotaFilter(context.Background(), tt.filter)
			accounts, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, service.PlatformOpenAI, "", "", "", 0, "")
			require.NoError(t, err)
			names := make([]string, 0, len(accounts))
			for _, account := range accounts {
				names = append(names, account.Name)
			}
			require.ElementsMatch(t, tt.want, names)
			require.Equal(t, int64(len(tt.want)), page.Total, "count query must apply the same quota predicates")

			all, err := repo.ListAllWithFilters(ctx, service.PlatformOpenAI, "", "", "", 0, "")
			require.NoError(t, err)
			require.Len(t, all, len(tt.want))
		})
	}
}
