package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseAccountListGroupsFilterValue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     string
		want    AccountListGroupsFilter
		wantErr bool
	}{
		{name: "empty means no restriction", raw: "", want: AccountListGroupsFilter{}},
		{name: "single group keeps legacy meaning", raw: "7", want: AccountListGroupsFilter{GroupIDs: []int64{7}}},
		{name: "zero keeps legacy no-filter meaning", raw: "0", want: AccountListGroupsFilter{}},
		{name: "ungrouped keeps legacy meaning", raw: "ungrouped", want: AccountListGroupsFilter{IncludeUngrouped: true}},
		{name: "multiple groups", raw: "7,9", want: AccountListGroupsFilter{GroupIDs: []int64{7, 9}}},
		{name: "groups with ungrouped", raw: "7,ungrouped", want: AccountListGroupsFilter{GroupIDs: []int64{7}, IncludeUngrouped: true}},
		{name: "duplicates collapse", raw: "7,7", want: AccountListGroupsFilter{GroupIDs: []int64{7}}},
		{name: "whitespace tolerated", raw: " 7 , 9 ", want: AccountListGroupsFilter{GroupIDs: []int64{7, 9}}},
		{name: "negative rejected", raw: "-3", wantErr: true},
		{name: "non numeric rejected", raw: "7,abc", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseAccountListGroupsFilterValue(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestAccountListGroupsFilterMatches(t *testing.T) {
	filter := AccountListGroupsFilter{GroupIDs: []int64{7, 9}}
	require.True(t, filter.Active())
	require.True(t, filter.Matches([]int64{9}))
	require.True(t, filter.Matches([]int64{1, 7}))
	require.False(t, filter.Matches([]int64{1}))
	require.False(t, filter.Matches(nil), "ungrouped only matches when explicitly selected")

	withUngrouped := AccountListGroupsFilter{GroupIDs: []int64{7}, IncludeUngrouped: true}
	require.True(t, withUngrouped.Matches(nil))
	require.True(t, withUngrouped.Matches([]int64{7}))

	require.True(t, AccountListGroupsFilter{}.Matches(nil), "an inactive filter matches everything")
}

func TestWithAccountListGroupsFilterSkipsInactiveFilter(t *testing.T) {
	ctx := WithAccountListGroupsFilter(t.Context(), AccountListGroupsFilter{})
	_, ok := AccountListGroupsFilterFromContext(ctx)
	require.False(t, ok)

	ctx = WithAccountListGroupsFilter(t.Context(), AccountListGroupsFilter{GroupIDs: []int64{3}})
	got, ok := AccountListGroupsFilterFromContext(ctx)
	require.True(t, ok)
	require.Equal(t, []int64{3}, got.GroupIDs)
}
