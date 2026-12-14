package repository

import (
	"context"

	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbpredicate "github.com/Wei-Shaw/sub2api/ent/predicate"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// accountQuotaFilterTimestampPattern accepts RFC 3339 timestamps with an
// explicit offset. Values are cast to timestamptz only after they match, so a
// malformed value in accounts.extra cannot make the list query fail.
const accountQuotaFilterTimestampPattern = `'^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])[T ]([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):?[0-5][0-9])$'`

const accountQuotaFilterNumberPattern = `'^-?[0-9]+(\.[0-9]+)?$'`

// applyAccountListQuotaFilter narrows q by the filter attached to ctx, if any.
// See service.AccountListQuotaFilter for the semantics of each bound.
func applyAccountListQuotaFilter(ctx context.Context, q *dbent.AccountQuery) *dbent.AccountQuery {
	filter, ok := service.AccountListQuotaFilterFromContext(ctx)
	if !ok {
		return q
	}
	return q.Where(dbpredicate.Account(func(s *entsql.Selector) {
		extra := s.C(dbaccount.FieldExtra)
		var predicates []*entsql.Predicate
		if filter.ResetCreditsMin != nil || filter.ResetCreditsMax != nil {
			predicates = append(predicates, accountQuotaRangePredicate(
				accountResetCreditCountExpr(extra),
				intBoundToAny(filter.ResetCreditsMin),
				intBoundToAny(filter.ResetCreditsMax),
			))
		}
		if filter.Remaining7dMin != nil || filter.Remaining7dMax != nil {
			predicates = append(predicates, accountQuotaRangePredicate(
				accountCodex7dRemainingExpr(extra),
				floatBoundToAny(filter.Remaining7dMin),
				floatBoundToAny(filter.Remaining7dMax),
			))
		}
		if filter.Reset7dInDaysMin != nil || filter.Reset7dInDaysMax != nil {
			predicates = append(predicates, accountQuotaRangePredicate(
				accountCodex7dResetInDaysExpr(extra),
				floatBoundToAny(filter.Reset7dInDaysMin),
				floatBoundToAny(filter.Reset7dInDaysMax),
			))
		}
		s.Where(entsql.And(predicates...))
	}))
}

// accountQuotaRangePredicate requires expr to be non-NULL and within the
// inclusive bounds. A NULL expr means the cached value is unknown.
func accountQuotaRangePredicate(expr string, minValue, maxValue any) *entsql.Predicate {
	return entsql.P(func(b *entsql.Builder) {
		b.WriteString("((" + expr + ") IS NOT NULL")
		if minValue != nil {
			b.WriteString(" AND (" + expr + ") >= ").Arg(minValue)
		}
		if maxValue != nil {
			b.WriteString(" AND (" + expr + ") <= ").Arg(maxValue)
		}
		b.WriteString(")")
	})
}

func intBoundToAny(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func floatBoundToAny(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}

// accountQuotaSafeTimestampExpr casts a text expression to timestamptz, or
// yields NULL when it is not an RFC 3339 timestamp.
func accountQuotaSafeTimestampExpr(text string) string {
	trimmed := "btrim(" + text + ")"
	return "(CASE WHEN " + trimmed + " ~ " + accountQuotaFilterTimestampPattern +
		" THEN " + trimmed + "::timestamptz END)"
}

// accountResetCreditCountExpr mirrors OpenAIQuotaResetCell's cached count:
// available_count clamped to [0, number of listed credits that have not
// expired]. Credits with a non-empty but unparseable expires_at are kept, as
// the UI keeps them. NULL when the snapshot has no numeric available_count.
func accountResetCreditCountExpr(extra string) string {
	countJSON := extra + " #> '{codex_reset_credit_snapshot,available_count}'"
	countText := extra + " #>> '{codex_reset_credit_snapshot,available_count}'"
	creditsJSON := extra + " #> '{codex_reset_credit_snapshot,credits}'"
	expiresText := "credit.value ->> 'expires_at'"
	unexpired := "COALESCE(" + accountQuotaSafeTimestampExpr(expiresText) + " > NOW(), TRUE)"
	listedUnexpired := "(SELECT count(*) FROM jsonb_array_elements(CASE WHEN jsonb_typeof(" + creditsJSON +
		") = 'array' THEN " + creditsJSON + " ELSE '[]'::jsonb END) AS credit(value)" +
		" WHERE jsonb_typeof(credit.value -> 'expires_at') = 'string'" +
		" AND btrim(" + expiresText + ") <> '' AND " + unexpired + ")"
	return "(CASE WHEN jsonb_typeof(" + countJSON + ") = 'number' THEN LEAST(GREATEST((" +
		countText + ")::numeric, 0), " + listedUnexpired + ") END)"
}

// accountCodexNumberExpr reads a numeric extra key stored as a JSON number or a
// plain decimal string. NULL otherwise.
func accountCodexNumberExpr(extra, key string) string {
	valueJSON := extra + " -> '" + key + "'"
	valueText := extra + " ->> '" + key + "'"
	return "(CASE WHEN jsonb_typeof(" + valueJSON + ") = 'number' THEN (" + valueText + ")::numeric" +
		" WHEN jsonb_typeof(" + valueJSON + ") = 'string' AND btrim(" + valueText + ") ~ " +
		accountQuotaFilterNumberPattern + " THEN btrim(" + valueText + ")::numeric END)"
}

// accountCodex7dRemainingExpr is the remaining 7d percentage in [0, 100]. An
// expired window counts as 100, as AccountUsageService reports 0% used once the
// reset time has passed.
func accountCodex7dRemainingExpr(extra string) string {
	used := accountCodexNumberExpr(extra, "codex_7d_used_percent")
	resetAt := accountQuotaSafeTimestampExpr(extra + " ->> 'codex_7d_reset_at'")
	return "(CASE WHEN " + used + " IS NULL THEN NULL" +
		" WHEN " + resetAt + " <= NOW() THEN 100::numeric" +
		" ELSE GREATEST(LEAST(100 - " + used + ", 100), 0) END)"
}

// accountCodex7dResetInDaysExpr is the number of days until codex_7d_reset_at.
// NULL when the reset time is unknown or already passed.
func accountCodex7dResetInDaysExpr(extra string) string {
	resetAt := accountQuotaSafeTimestampExpr(extra + " ->> 'codex_7d_reset_at'")
	return "(CASE WHEN " + resetAt + " > NOW() THEN EXTRACT(EPOCH FROM (" + resetAt +
		" - NOW())) / 86400 END)"
}
