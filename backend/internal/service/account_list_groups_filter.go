package service

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// AccountListGroupsFilter narrows the admin account list to one or more groups.
// It travels in the context, like AccountListQuotaFilter, so selecting several
// groups does not change the interfaces an upstream rebase touches. The
// existing single group parameter still works; parsing both into one filter
// keeps one query path.
type AccountListGroupsFilter struct {
	// GroupIDs are the selected group IDs. Empty means "no group restriction".
	GroupIDs []int64
	// IncludeUngrouped also matches accounts that belong to no group.
	IncludeUngrouped bool
}

// Active reports whether the filter restricts anything.
func (f AccountListGroupsFilter) Active() bool {
	return len(f.GroupIDs) > 0 || f.IncludeUngrouped
}

// Validate rejects non-positive group IDs, which the account list reserves for
// the ungrouped sentinel.
func (f AccountListGroupsFilter) Validate() error {
	for _, groupID := range f.GroupIDs {
		if groupID <= 0 {
			return fmt.Errorf("group ids must be positive")
		}
	}
	return nil
}

// Matches reports whether the account's groups satisfy the filter. It is used by
// the frontend's client-side filter snapshot and by tests.
func (f AccountListGroupsFilter) Matches(accountGroupIDs []int64) bool {
	if !f.Active() {
		return true
	}
	if len(accountGroupIDs) == 0 {
		return f.IncludeUngrouped
	}
	for _, groupID := range accountGroupIDs {
		if slices.Contains(f.GroupIDs, groupID) {
			return true
		}
	}
	return false
}

type accountListGroupsFilterContextKey struct{}

// WithAccountListGroupsFilter attaches the filter to ctx for the account
// repository. An inactive filter leaves ctx unchanged.
func WithAccountListGroupsFilter(ctx context.Context, filter AccountListGroupsFilter) context.Context {
	if !filter.Active() {
		return ctx
	}
	return context.WithValue(ctx, accountListGroupsFilterContextKey{}, filter)
}

// AccountListGroupsFilterFromContext returns the filter attached by
// WithAccountListGroupsFilter.
func AccountListGroupsFilterFromContext(ctx context.Context) (AccountListGroupsFilter, bool) {
	if ctx == nil {
		return AccountListGroupsFilter{}, false
	}
	filter, ok := ctx.Value(accountListGroupsFilterContextKey{}).(AccountListGroupsFilter)
	return filter, ok && filter.Active()
}

// ParseAccountListGroupsFilterValue parses the account list's group filter
// value: a comma separated list of group IDs where "ungrouped" matches accounts
// without a group. Values are already trimmed by the caller's query parser.
func ParseAccountListGroupsFilterValue(raw string) (AccountListGroupsFilter, error) {
	var filter AccountListGroupsFilter
	for _, part := range strings.Split(raw, ",") {
		value := strings.TrimSpace(part)
		switch value {
		case "":
			continue
		case AccountListGroupUngroupedValue:
			filter.IncludeUngrouped = true
		case "0":
			// The account list has always read group=0 as "no group filter".
			continue
		default:
			groupID, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return AccountListGroupsFilter{}, fmt.Errorf("invalid group filter %q", value)
			}
			if groupID < 0 {
				return AccountListGroupsFilter{}, fmt.Errorf("invalid group filter %q", value)
			}
			if !slices.Contains(filter.GroupIDs, groupID) {
				filter.GroupIDs = append(filter.GroupIDs, groupID)
			}
		}
	}
	return filter, nil
}
