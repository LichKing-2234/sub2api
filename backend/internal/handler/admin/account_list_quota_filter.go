package admin

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Query and JSON names of the account list quota filter bounds.
const (
	accountListResetCreditsMinParam  = "reset_credits_min"
	accountListResetCreditsMaxParam  = "reset_credits_max"
	accountListRemaining7dMinParam   = "quota_7d_remaining_min"
	accountListRemaining7dMaxParam   = "quota_7d_remaining_max"
	accountListReset7dInDaysMinParam = "reset_7d_days_min"
	accountListReset7dInDaysMaxParam = "reset_7d_days_max"
)

// AccountListQuotaFilterFields carries the quota filter bounds in JSON request
// bodies, such as filtered bulk updates.
type AccountListQuotaFilterFields struct {
	ResetCreditsMin  *int     `json:"reset_credits_min,omitempty"`
	ResetCreditsMax  *int     `json:"reset_credits_max,omitempty"`
	Remaining7dMin   *float64 `json:"quota_7d_remaining_min,omitempty"`
	Remaining7dMax   *float64 `json:"quota_7d_remaining_max,omitempty"`
	Reset7dInDaysMin *float64 `json:"reset_7d_days_min,omitempty"`
	Reset7dInDaysMax *float64 `json:"reset_7d_days_max,omitempty"`
}

func (f AccountListQuotaFilterFields) toService() service.AccountListQuotaFilter {
	return service.AccountListQuotaFilter{
		ResetCreditsMin:  f.ResetCreditsMin,
		ResetCreditsMax:  f.ResetCreditsMax,
		Remaining7dMin:   f.Remaining7dMin,
		Remaining7dMax:   f.Remaining7dMax,
		Reset7dInDaysMin: f.Reset7dInDaysMin,
		Reset7dInDaysMax: f.Reset7dInDaysMax,
	}
}

func invalidAccountQuotaFilter(err error) error {
	return infraerrors.BadRequest("INVALID_ACCOUNT_QUOTA_FILTER", err.Error())
}

// parseAccountListQuotaFilter reads the quota filter bounds from the query
// string. Empty values are treated as unset.
func parseAccountListQuotaFilter(c *gin.Context) (service.AccountListQuotaFilter, error) {
	var filter service.AccountListQuotaFilter
	var err error
	if filter.ResetCreditsMin, err = parseAccountQuotaIntQuery(c, accountListResetCreditsMinParam); err != nil {
		return filter, err
	}
	if filter.ResetCreditsMax, err = parseAccountQuotaIntQuery(c, accountListResetCreditsMaxParam); err != nil {
		return filter, err
	}
	if filter.Remaining7dMin, err = parseAccountQuotaFloatQuery(c, accountListRemaining7dMinParam); err != nil {
		return filter, err
	}
	if filter.Remaining7dMax, err = parseAccountQuotaFloatQuery(c, accountListRemaining7dMaxParam); err != nil {
		return filter, err
	}
	if filter.Reset7dInDaysMin, err = parseAccountQuotaFloatQuery(c, accountListReset7dInDaysMinParam); err != nil {
		return filter, err
	}
	if filter.Reset7dInDaysMax, err = parseAccountQuotaFloatQuery(c, accountListReset7dInDaysMaxParam); err != nil {
		return filter, err
	}
	if err := filter.Validate(); err != nil {
		return filter, invalidAccountQuotaFilter(err)
	}
	return filter, nil
}

// withAccountListQuotaFilterQuery parses the quota filter from the query string
// and attaches it to ctx for the account list repository.
func withAccountListQuotaFilterQuery(ctx context.Context, c *gin.Context) (context.Context, error) {
	filter, err := parseAccountListQuotaFilter(c)
	if err != nil {
		return ctx, err
	}
	return service.WithAccountListQuotaFilter(ctx, filter), nil
}

func parseAccountQuotaIntQuery(c *gin.Context, name string) (*int, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return nil, invalidAccountQuotaFilter(fmt.Errorf("%s must be an integer", name))
	}
	return &value, nil
}

func parseAccountQuotaFloatQuery(c *gin.Context, name string) (*float64, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, invalidAccountQuotaFilter(fmt.Errorf("%s must be a number", name))
	}
	return &value, nil
}
