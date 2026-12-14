package service

import (
	"context"
	"fmt"
	"math"
)

// AccountListQuotaFilter narrows the admin account list by the OpenAI Codex
// quota state cached in accounts.extra. Every bound is optional and inclusive.
// When a bound is set, accounts without the corresponding cached value are
// excluded, because their state is unknown.
//
//   - ResetCredits* compares the unexpired count in codex_reset_credit_snapshot,
//     the same count the account list shows next to the "次数" button.
//   - Remaining7d* compares 100 - codex_7d_used_percent. A window whose
//     codex_7d_reset_at has passed counts as fully remaining (100), matching the
//     usage bar, which drops expired windows to 0% used.
//   - Reset7dInDays* compares the days until codex_7d_reset_at. Windows whose
//     reset time has passed have no known next reset and are excluded.
type AccountListQuotaFilter struct {
	ResetCreditsMin  *int
	ResetCreditsMax  *int
	Remaining7dMin   *float64
	Remaining7dMax   *float64
	Reset7dInDaysMin *float64
	Reset7dInDaysMax *float64
}

// Active reports whether any bound is set.
func (f AccountListQuotaFilter) Active() bool {
	return f.ResetCreditsMin != nil || f.ResetCreditsMax != nil ||
		f.Remaining7dMin != nil || f.Remaining7dMax != nil ||
		f.Reset7dInDaysMin != nil || f.Reset7dInDaysMax != nil
}

// Validate rejects negative counts, percentages outside 0..100, negative or
// non-finite days, and ranges whose minimum exceeds the maximum.
func (f AccountListQuotaFilter) Validate() error {
	if f.ResetCreditsMin != nil && *f.ResetCreditsMin < 0 {
		return fmt.Errorf("reset_credits_min must be >= 0")
	}
	if f.ResetCreditsMax != nil && *f.ResetCreditsMax < 0 {
		return fmt.Errorf("reset_credits_max must be >= 0")
	}
	if f.ResetCreditsMin != nil && f.ResetCreditsMax != nil && *f.ResetCreditsMin > *f.ResetCreditsMax {
		return fmt.Errorf("reset_credits_min must be <= reset_credits_max")
	}
	if err := validateQuotaFilterRange("quota_7d_remaining", f.Remaining7dMin, f.Remaining7dMax, 100); err != nil {
		return err
	}
	return validateQuotaFilterRange("reset_7d_days", f.Reset7dInDaysMin, f.Reset7dInDaysMax, math.Inf(1))
}

func validateQuotaFilterRange(name string, minValue, maxValue *float64, upper float64) error {
	bounds := []struct {
		suffix string
		value  *float64
	}{{"min", minValue}, {"max", maxValue}}
	for _, bound := range bounds {
		suffix, value := bound.suffix, bound.value
		if value == nil {
			continue
		}
		if math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 || *value > upper {
			if math.IsInf(upper, 1) {
				return fmt.Errorf("%s_%s must be a finite number >= 0", name, suffix)
			}
			return fmt.Errorf("%s_%s must be between 0 and %g", name, suffix, upper)
		}
	}
	if minValue != nil && maxValue != nil && *minValue > *maxValue {
		return fmt.Errorf("%s_min must be <= %s_max", name, name)
	}
	return nil
}

type accountListQuotaFilterContextKey struct{}

// WithAccountListQuotaFilter attaches the filter to ctx for the account
// repository's ListWithFilters and ListAllWithFilters. The filter travels in
// the context instead of the method signatures so this fork-only feature does
// not change interfaces that upstream rebases touch. An inactive filter leaves
// ctx unchanged.
func WithAccountListQuotaFilter(ctx context.Context, filter AccountListQuotaFilter) context.Context {
	if !filter.Active() {
		return ctx
	}
	return context.WithValue(ctx, accountListQuotaFilterContextKey{}, filter)
}

// AccountListQuotaFilterFromContext returns the filter attached by
// WithAccountListQuotaFilter.
func AccountListQuotaFilterFromContext(ctx context.Context) (AccountListQuotaFilter, bool) {
	if ctx == nil {
		return AccountListQuotaFilter{}, false
	}
	filter, ok := ctx.Value(accountListQuotaFilterContextKey{}).(AccountListQuotaFilter)
	return filter, ok && filter.Active()
}
