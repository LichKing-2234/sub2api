package service

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountListQuotaFilter_Validate(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	floatPtr := func(v float64) *float64 { return &v }

	valid := []AccountListQuotaFilter{
		{},
		{ResetCreditsMin: intPtr(0), ResetCreditsMax: intPtr(0)},
		{Remaining7dMin: floatPtr(0), Remaining7dMax: floatPtr(100)},
		{Reset7dInDaysMin: floatPtr(1.5), Reset7dInDaysMax: floatPtr(30)},
	}
	for _, filter := range valid {
		require.NoError(t, filter.Validate())
	}

	invalid := []AccountListQuotaFilter{
		{ResetCreditsMin: intPtr(-1)},
		{ResetCreditsMin: intPtr(3), ResetCreditsMax: intPtr(2)},
		{Remaining7dMax: floatPtr(100.5)},
		{Remaining7dMin: floatPtr(-1)},
		{Remaining7dMin: floatPtr(50), Remaining7dMax: floatPtr(10)},
		{Reset7dInDaysMin: floatPtr(-0.1)},
		{Reset7dInDaysMax: floatPtr(math.Inf(1))},
		{Reset7dInDaysMax: floatPtr(math.NaN())},
		{Reset7dInDaysMin: floatPtr(5), Reset7dInDaysMax: floatPtr(4)},
	}
	for _, filter := range invalid {
		require.Error(t, filter.Validate())
	}
}

func TestAccountListQuotaFilter_Context(t *testing.T) {
	_, ok := AccountListQuotaFilterFromContext(context.Background())
	require.False(t, ok)

	ctx := WithAccountListQuotaFilter(context.Background(), AccountListQuotaFilter{})
	_, ok = AccountListQuotaFilterFromContext(ctx)
	require.False(t, ok, "inactive filters are not attached")

	minCredits := 1
	ctx = WithAccountListQuotaFilter(context.Background(), AccountListQuotaFilter{ResetCreditsMin: &minCredits})
	got, ok := AccountListQuotaFilterFromContext(ctx)
	require.True(t, ok)
	require.Equal(t, 1, *got.ResetCreditsMin)
}
