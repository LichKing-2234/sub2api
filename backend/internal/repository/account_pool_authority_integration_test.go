//go:build integration

package repository

import (
	"context"
	"database/sql"
	"net/url"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountPoolAuthorityPinsGroupsAccountsAndSubscriptions(t *testing.T) {
	ctx := context.Background()
	pool := newAccountPoolTest(t)
	target := pool.account(pool.a, pool.b)
	_, subscription := createAccountPoolSubscription(t, pool.a, service.SubscriptionStatusActive, time.Now().Add(time.Hour))
	foreignClient, foreignDB := newAccountPoolAuthorityTestDatabase(t)
	foreignAccountRepo := newAccountRepositoryWithSQL(foreignClient, foreignDB, nil)
	groupRepo := newGroupRepositoryWithSQL(foreignClient, foreignDB)
	userRepo := newUserRepositoryWithSQL(foreignClient, foreignDB)

	authorityID, err := pool.repo.AccountPoolAuthorityID(ctx)
	require.NoError(t, err)
	foreignID, err := foreignAccountRepo.AccountPoolAuthorityID(ctx)
	require.NoError(t, err)
	require.NotEqual(t, authorityID, foreignID)
	require.ErrorIs(t, foreignAccountRepo.WithAccountPoolAuthorityRead(ctx, authorityID, func(context.Context, string) {
		t.Fatal("a mismatched source must not run the read")
	}), service.ErrAccountPoolAuthorityMismatch)

	require.NoError(t, pool.repo.WithAccountPoolAuthorityRead(ctx, authorityID, func(readCtx context.Context, verified string) {
		require.Equal(t, authorityID, verified)
		// The repository defaults point at the other database. The verified
		// read context must supply all three authoritative projections.
		groups, err := groupRepo.ListActiveByPlatform(readCtx, service.PlatformOpenAI)
		require.NoError(t, err)
		requireAuthorityGroup(t, groups, pool.a)
		params := pagination.PaginationParams{Page: 1, PageSize: 20}
		page, _, err := groupRepo.ListBindableWithFilters(readCtx,
			pagination.PaginationParams{Page: 1, PageSize: 20, SortBy: "account_count"},
			service.PlatformOpenAI, service.StatusActive, t.Name(), nil)
		require.NoError(t, err)
		requireAuthorityGroup(t, page, pool.a)
		accounts, _, err := foreignAccountRepo.ListWithFilters(readCtx, params, service.PlatformOpenAI, "", "", t.Name(), 0, "")
		require.NoError(t, err)
		require.Len(t, accounts, 1)
		require.Equal(t, target, accounts[0].ID)
		require.ElementsMatch(t, []int64{pool.a, pool.b}, accounts[0].GroupIDs)

		var email string
		require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT email FROM users WHERE id = $1`, subscription.UserID).Scan(&email))
		includeSubscriptions := true
		users, _, err := userRepo.ListWithFilters(readCtx, params, service.UserListFilters{Search: email, IncludeSubscriptions: &includeSubscriptions})
		require.NoError(t, err)
		require.Len(t, users, 1)
		require.Len(t, users[0].Subscriptions, 1)
		require.Equal(t, subscription.ID, users[0].Subscriptions[0].ID)
		require.Equal(t, pool.a, users[0].Subscriptions[0].GroupID)
	}))
}

func TestAccountPoolAuthorityAndReceiptBoundToSourceAndCredential(t *testing.T) {
	ctx := context.Background()
	pool := newAccountPoolTest(t)
	target := pool.account(pool.a, pool.b)
	original := pool.key(pool.a)
	otherKey := pool.key(pool.a)
	sourceID, err := pool.repo.AccountPoolAuthorityID(ctx)
	require.NoError(t, err)
	batch := pool.batch("authority-receipt", makePoolChange(target, pool.a, poolRelation(pool.a, "40"), poolRelation(pool.a, "17")))
	batch.AuthorityID = "b720e390-7704-4831-a091-546725eeb85c"
	require.ErrorIs(t, original.commit(batch), service.ErrAccountPoolAuthorityMismatch)
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(original.ctx, sourceID, batch.OperationKey), service.ErrAccountPoolReceiptUnknown)
	pool.requireRelations(target, map[int64]int{pool.a: 17, pool.b: 18})
	pool.requireEvents(target, 0)
	var receipts int
	principal := adminaccess.FromContext(original.ctx)
	require.NoError(t, integrationDB.QueryRow(`SELECT count(*) FROM idempotency_records WHERE scope=$1`,
		accountPoolReceiptScope(principal.KeyID)).Scan(&receipts))
	require.Zero(t, receipts, "a mismatched submission and a receipt lookup do not reserve an operation")

	batch.AuthorityID = sourceID
	require.NoError(t, original.commit(batch))
	require.NoError(t, pool.repo.LookupAccountPoolReceipt(original.ctx, sourceID, batch.OperationKey))
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(otherKey.ctx, sourceID, batch.OperationKey), service.ErrAccountPoolReceiptUnknown)
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(original.ctx, "b720e390-7704-4831-a091-546725eeb85c", batch.OperationKey), service.ErrAccountPoolAuthorityMismatch)

	legacy := pool.batch("legacy-receipt", makePoolChange(target, pool.a, poolRelation(pool.a, "41"), poolRelation(pool.a, "40")))
	require.NoError(t, original.commit(legacy))
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(original.ctx, sourceID, legacy.OperationKey), service.ErrAccountPoolReceiptUnknown)

	// Lease expiry is an unknown result even before cleanup removes the row.
	expiring := pool.batch("expired-receipt", makePoolChange(target, pool.a, poolRelation(pool.a, "42"), poolRelation(pool.a, "41")))
	expiring.AuthorityID = sourceID
	require.NoError(t, original.commit(expiring))
	_, err = integrationDB.Exec(`UPDATE idempotency_records SET expires_at=clock_timestamp() - interval '1 minute'
		WHERE scope=$1 AND idempotency_key_hash=$2`, accountPoolReceiptScope(principal.KeyID), service.HashIdempotencyKey(expiring.OperationKey))
	require.NoError(t, err)
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(original.ctx, sourceID, expiring.OperationKey), service.ErrAccountPoolReceiptUnknown)

	// The same key ID with a later authenticated version cannot observe an
	// earlier version's result, even if the rule set remains the same.
	refreshed := *principal
	require.NoError(t, integrationDB.QueryRow(`UPDATE scoped_admin_api_keys SET updated_at=clock_timestamp()
		WHERE id=$1 RETURNING updated_at`, principal.KeyID).Scan(&refreshed.KeyUpdatedAt))
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(original.ctx, sourceID, batch.OperationKey), service.ErrAccountPoolScopeDenied)
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(adminaccess.WithPrincipal(ctx, &refreshed), sourceID, batch.OperationKey), service.ErrAccountPoolReceiptUnknown)
	pool.requireRelations(target, map[int64]int{pool.a: 42, pool.b: 18})
	pool.requireEvents(target, 3)
}

func newAccountPoolAuthorityTestDatabase(t *testing.T) (*dbent.Client, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dsn, err := url.Parse(integrationDSN)
	require.NoError(t, err)
	const dbName = "relay_authority_read_test"
	_, err = integrationDB.ExecContext(ctx, `CREATE DATABASE relay_authority_read_test`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = integrationDB.ExecContext(ctx, `DROP DATABASE relay_authority_read_test`) })
	dsn.Path = "/" + dbName
	db, err := sql.Open("postgres", dsn.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, ApplyMigrations(ctx, db))
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	return client, db
}

func requireAuthorityGroup(t *testing.T, groups []service.Group, id int64) {
	t.Helper()
	for _, group := range groups {
		if group.ID == id {
			require.EqualValues(t, 1, group.AccountCount)
			return
		}
	}
	t.Fatalf("verified group %d is missing", id)
}
