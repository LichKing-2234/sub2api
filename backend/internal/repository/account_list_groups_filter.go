package repository

import (
	"context"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	dbpredicate "github.com/Wei-Shaw/sub2api/ent/predicate"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// applyAccountListGroupsFilter narrows q by the groups filter attached to ctx,
// if any. Selecting several groups keeps the OR semantics of the single-group
// parameter, so the account list and its client-side "matches current filters"
// snapshot agree.
func applyAccountListGroupsFilter(ctx context.Context, q *dbent.AccountQuery) *dbent.AccountQuery {
	filter, ok := service.AccountListGroupsFilterFromContext(ctx)
	if !ok {
		return q
	}
	predicates := make([]dbpredicate.Account, 0, 2)
	if len(filter.GroupIDs) > 0 {
		predicates = append(predicates, dbaccount.HasAccountGroupsWith(dbaccountgroup.GroupIDIn(filter.GroupIDs...)))
	}
	if filter.IncludeUngrouped {
		predicates = append(predicates, dbaccount.Not(dbaccount.HasAccountGroups()))
	}
	switch len(predicates) {
	case 1:
		return q.Where(predicates[0])
	case 2:
		return q.Where(dbaccount.Or(predicates...))
	default:
		return q
	}
}
