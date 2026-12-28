//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestAccountPoolSubscriptionGuardBlocksLastRemoval(t *testing.T) {
	for _, withCount := range []bool{false, true} {
		name := "relationship CAS"
		if withCount {
			name = "relationship and group count CAS"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pool := newAccountPoolTest(t)
			earlier := pool.account(pool.b)
			target := pool.account(pool.a, pool.b)
			subs, sub := createAccountPoolSubscription(t, pool.a, service.SubscriptionStatusActive, time.Now().Add(time.Hour))
			batch := pool.batch("remove-last-native-member",
				makePoolChange(earlier, pool.b, poolRelation(pool.b, "40"), poolRelation(pool.b, "17")),
				makePoolChange(target, pool.a, poolRelation(pool.a, "null"), poolRelation(pool.a, "17")),
			)
			credential := pool.key(pool.a, pool.b)
			if withCount {
				count := int64(1)
				batch.ExpectedPoolCounts = []service.AccountPoolCount{{GroupID: pool.a, AccountCount: &count}}
				credential = pool.keyWithCapacity(pool.a, pool.a, pool.b)
			}

			require.ErrorIs(t, pool.key(pool.b).commit(batch), service.ErrAccountPoolScopeDenied)
			require.ErrorIs(t, credential.commit(batch), service.ErrAccountPoolActiveSubscriptions)
			pool.requireRelations(target, map[int64]int{pool.a: 17, pool.b: 18})
			pool.requireRelations(earlier, map[int64]int{pool.b: 17})
			pool.requireEvents(target, 0)
			pool.requireEvents(earlier, 0)

			// A normal revocation makes the same request eligible. Its key
			// can be used because the rejected transaction left no receipt.
			require.NoError(t, subs.Delete(ctx, sub.ID))
			require.NoError(t, credential.commit(batch))
			pool.requireRelations(target, map[int64]int{pool.b: 18})
			pool.requireRelations(earlier, map[int64]int{pool.b: 40})
			pool.requireEvents(target, 1)
			pool.requireEvents(earlier, 1)
		})
	}
}

func TestAccountPoolSubscriptionGuardAllowsNonemptyAndExpired(t *testing.T) {
	t.Run("same batch retains native member", func(t *testing.T) {
		pool := newAccountPoolTest(t)
		target := pool.account(pool.a, pool.b)
		replacement := pool.account(pool.b)
		createAccountPoolSubscription(t, pool.a, service.SubscriptionStatusActive, time.Now().Add(time.Hour))
		batch := pool.batch("keep-native-coverage",
			makePoolChange(target, pool.a, poolRelation(pool.a, "null"), poolRelation(pool.a, "17")),
			makePoolChange(replacement, pool.b, poolRelation(pool.a, "50")),
		)
		credential := pool.key(pool.a, pool.b)
		require.NoError(t, credential.commit(batch))
		pool.requireRelations(target, map[int64]int{pool.b: 18})
		pool.requireRelations(replacement, map[int64]int{pool.a: 50, pool.b: 17})
	})

	t.Run("expiry determines active status", func(t *testing.T) {
		pool := newAccountPoolTest(t)
		target := pool.account(pool.a, pool.b)
		subs, _ := createAccountPoolSubscription(t, pool.a, service.SubscriptionStatusActive, time.Now().Add(-time.Hour))
		batch := pool.batch("remove-last-native-member", makePoolChange(target, pool.a, poolRelation(pool.a, "null"), poolRelation(pool.a, "17")))
		require.NoError(t, pool.key(pool.a).commit(batch))
		pool.requireRelations(target, map[int64]int{pool.b: 18})
		count, err := subs.CountActiveByGroupID(context.Background(), pool.a)
		require.NoError(t, err)
		require.Zero(t, count)
	})
}

func TestAccountPoolSubscriptionGuardRejectsBusySubscription(t *testing.T) {
	pool := newAccountPoolTest(t)
	target := pool.account(pool.a, pool.b)
	subs, sub := createAccountPoolSubscription(t, pool.a, service.SubscriptionStatusExpired, time.Now().Add(-time.Hour))

	// Even an inactive row must be stable when the guarded transaction
	// checks that the pool can be cleared.
	writer := testEntTx(t)
	writerCtx := dbent.NewTxContext(context.Background(), writer)
	require.NoError(t, subs.UpdateNotes(writerCtx, sub.ID, "isolated admin update"))

	credential := pool.key(pool.a)
	batch := pool.batch("remove-with-subscription-writer",
		makePoolChange(target, pool.a, poolRelation(pool.a, "null"), poolRelation(pool.a, "17")),
	)
	var lockErr *pq.Error
	require.ErrorAs(t, credential.commit(batch), &lockErr)
	require.Equal(t, "55P03", string(lockErr.Code))
	pool.requireRelations(target, map[int64]int{pool.a: 17, pool.b: 18})
	pool.requireEvents(target, 0)

	require.NoError(t, writer.Commit())
	require.NoError(t, credential.commit(batch))
	pool.requireRelations(target, map[int64]int{pool.b: 18})
	pool.requireEvents(target, 1)
}

func createAccountPoolSubscription(t *testing.T, groupID int64, status string, expiresAt time.Time) (*userSubscriptionRepository, *service.UserSubscription) {
	t.Helper()
	client := testEntClient(t)
	user := mustCreateUser(t, client, &service.User{})
	t.Cleanup(func() {
		_, _ = integrationDB.Exec(`DELETE FROM user_subscriptions WHERE user_id=$1`, user.ID)
		_, _ = integrationDB.Exec(`DELETE FROM users WHERE id=$1`, user.ID)
	})
	repo := &userSubscriptionRepository{client: client}
	sub := &service.UserSubscription{
		UserID: user.ID, GroupID: groupID, Status: status,
		StartsAt: expiresAt.Add(-24 * time.Hour), ExpiresAt: expiresAt,
	}
	require.NoError(t, repo.Create(context.Background(), sub))
	return repo, sub
}
