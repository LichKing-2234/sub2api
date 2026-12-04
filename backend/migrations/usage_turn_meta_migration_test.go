package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The usage_turn_meta migration must stay a standalone CREATE TABLE: it may not
// alter, lock or drop any existing table, and it must give up quickly instead of
// queueing behind a long-running query.
func TestUsageTurnMetaMigrationIsStandaloneAndBounded(t *testing.T) {
	content, err := FS.ReadFile("253_usage_turn_meta.sql")
	require.NoError(t, err)

	var statements []string
	for _, line := range strings.Split(string(content), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "--") {
			statements = append(statements, trimmed)
		}
	}
	sql := strings.ToLower(strings.Join(strings.Fields(strings.Join(statements, " ")), " "))

	require.True(t, strings.HasPrefix(sql, "set local lock_timeout = '5s';"), "lock_timeout must be the first statement")
	require.Contains(t, sql, "create table if not exists usage_turn_meta (")
	require.Contains(t, sql, "create index if not exists idx_usage_turn_meta_created_at on usage_turn_meta (created_at);")
	require.Contains(t, sql, "create index if not exists idx_usage_turn_meta_user_id_created_at on usage_turn_meta (user_id, created_at);")

	for _, forbidden := range []string{"alter table", "drop ", "usage_logs", "lock table", "concurrently", "update ", "delete ", "insert "} {
		require.NotContains(t, sql, forbidden)
	}
	require.Equal(t, 4, strings.Count(sql, ";"), "only SET + CREATE TABLE + two CREATE INDEX are expected")
}
