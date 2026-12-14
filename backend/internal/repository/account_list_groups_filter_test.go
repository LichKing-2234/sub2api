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
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type groupsFilterQueryRecorder struct {
	queries []string
}

func (m *groupsFilterQueryRecorder) Match(expectedSQL, actualSQL string) error {
	m.queries = append(m.queries, actualSQL)
	return nil
}

// Selecting several groups must OR the membership tests instead of narrowing to
// a single group, and ungrouped must OR in "no account groups".
func TestListWithFilters_AppliesMultiGroupFilterFromContext(t *testing.T) {
	for _, tc := range []struct {
		name     string
		filter   service.AccountListGroupsFilter
		contains []string
	}{
		{
			name:   "several groups",
			filter: service.AccountListGroupsFilter{GroupIDs: []int64{7, 9}},
			contains: []string{
				`AND account_groups.group_id IN (`,
			},
		},
		{
			name:   "groups plus ungrouped",
			filter: service.AccountListGroupsFilter{GroupIDs: []int64{7}, IncludeUngrouped: true},
			contains: []string{
				`AND account_groups.group_id IN (`,
				`NOT (EXISTS (SELECT account_groups.account_id FROM account_groups WHERE accounts.id = account_groups.account_id))`,
			},
		},
		{
			name:   "ungrouped only",
			filter: service.AccountListGroupsFilter{IncludeUngrouped: true},
			contains: []string{
				`NOT (EXISTS (SELECT account_groups.account_id FROM account_groups WHERE accounts.id = account_groups.account_id))`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &groupsFilterQueryRecorder{}
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(recorder))
			require.NoError(t, err)
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			t.Cleanup(func() { _ = client.Close() })
			repo := newAccountRepositoryWithSQL(client, db, nil)

			mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"id"}))

			ctx := service.WithAccountListGroupsFilter(context.Background(), tc.filter)
			_, _, err = repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "", "", 0, "")
			require.NoError(t, mock.ExpectationsWereMet())
			require.NoError(t, err)

			// The count query also carries the filter; assert on both so a filter
			// applied to only one of them cannot inflate or shrink the page.
			require.Len(t, recorder.queries, 2)
			for _, query := range recorder.queries {
				normalized := strings.ReplaceAll(query, `"`, "")
				for _, want := range tc.contains {
					require.Contains(t, normalized, want)
				}
			}
		})
	}
}

func TestListWithFilters_NoGroupFilterWithoutContextFilter(t *testing.T) {
	recorder := &groupsFilterQueryRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(recorder))
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)

	mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(".*").WillReturnRows(sqlmock.NewRows([]string{"id"}))

	_, _, err = repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "", "", 0, "")
	require.NoError(t, mock.ExpectationsWereMet())
	require.NoError(t, err)
	require.Regexp(t, regexp.MustCompile(`^SELECT.*FROM "accounts" WHERE "accounts"\."deleted_at" IS NULL`), recorder.queries[1])
	require.NotContains(t, recorder.queries[1], "account_groups")
}
