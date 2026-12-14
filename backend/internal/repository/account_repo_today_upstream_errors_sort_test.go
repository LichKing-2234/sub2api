package repository

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/stretchr/testify/require"
)

type recordingQueryMatcher struct {
	queries []string
}

func (m *recordingQueryMatcher) Match(expectedSQL, actualSQL string) error {
	m.queries = append(m.queries, actualSQL)
	return nil
}

// The today-upstream-errors sort embeds a correlated COUNT over ops_error_logs
// in ORDER BY. It must bind today's start through a real query argument: a
// literal would drift from the today-stats cell, and a mismatched placeholder
// number would make every account list request fail.
func TestListWithFilters_SortByTodayUpstreamErrorsBindsTodayArgument(t *testing.T) {
	recorder := &recordingQueryMatcher{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(recorder))
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)

	mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"id"}))

	_, _, err = repo.ListWithFilters(context.Background(), pagination.PaginationParams{
		Page:      1,
		PageSize:  20,
		SortBy:    "today_upstream_errors",
		SortOrder: "desc",
	}, "", "", "", "", 0, "")
	require.NoError(t, mock.ExpectationsWereMet())
	require.NoError(t, err)

	// The second captured query is the account list itself.
	require.Len(t, recorder.queries, 2, strings.Join(recorder.queries, "\n===QUERY===\n"))
	listQuery := recorder.queries[1]
	require.Contains(t, listQuery, "ORDER BY (SELECT COUNT(*) FROM ops_error_logs WHERE account_id = \"accounts\".\"id\"")
	// The boundary must be the same instant today's stats query uses, and it must
	// be an unambiguous timestamptz literal: without the offset and cast Postgres
	// reads it in the session TimeZone and the window shifts.
	boundary := timezone.Today().Format("2006-01-02T15:04:05Z07:00")
	require.Contains(t, listQuery, "created_at >= '"+boundary+"'::timestamptz")
	require.Regexp(t, regexp.MustCompile(`'\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}'::timestamptz`), listQuery)
	require.Regexp(t, regexp.MustCompile(`(?s)AND error_owner = 'provider' AND NOT is_business_limited\) DESC NULLS LAST`), listQuery)
	require.False(t, strings.Contains(listQuery, "? "), "the ORDER BY expression must not leave unbound placeholders")
}
