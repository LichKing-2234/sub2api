package admin

import (
	"context"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// parseAccountListGroupsQuery reads the account list's group filter. A single
// value keeps the original numeric/ungrouped meaning; a comma separated list
// selects several groups (and optionally ungrouped) through one OR predicate.
func parseAccountListGroupsQuery(c *gin.Context) (service.AccountListGroupsFilter, error) {
	filter, err := service.ParseAccountListGroupsFilterValue(c.Query("group"))
	if err != nil {
		return service.AccountListGroupsFilter{}, infraerrors.BadRequest("INVALID_GROUP_FILTER", err.Error())
	}
	return filter, nil
}

// parseAccountListGroupID keeps the single-group repository argument working
// and reports the selection that needs the context filter. A lone group is
// passed as groupID, exactly as before, so existing behaviour is unchanged.
func parseAccountListGroupID(c *gin.Context) (int64, service.AccountListGroupsFilter, error) {
	filter, err := parseAccountListGroupsQuery(c)
	if err != nil {
		return 0, service.AccountListGroupsFilter{}, err
	}
	switch {
	case len(filter.GroupIDs) == 1 && !filter.IncludeUngrouped:
		return filter.GroupIDs[0], service.AccountListGroupsFilter{}, nil
	case len(filter.GroupIDs) == 0 && filter.IncludeUngrouped:
		return service.AccountListGroupUngrouped, service.AccountListGroupsFilter{}, nil
	default:
		return 0, filter, nil
	}
}

// withAccountListGroupsFilterQuery attaches a multi-group selection to ctx for
// the account list repository.
func withAccountListGroupsFilterQuery(ctx context.Context, filter service.AccountListGroupsFilter) context.Context {
	return service.WithAccountListGroupsFilter(ctx, filter)
}
