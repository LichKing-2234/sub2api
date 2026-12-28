//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestLegacyPoolRelationshipRepro(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	groupA, err := client.Group.Create().SetName("legacy-repro-a").Save(ctx)
	require.NoError(t, err)
	groupB, err := client.Group.Create().SetName("legacy-repro-b").Save(ctx)
	require.NoError(t, err)
	account := &service.Account{Name: "legacy-repro", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
	require.NoError(t, repo.CreateWithAccountGroups(ctx, account, []service.AccountGroup{
		{GroupID: groupA.ID, Priority: 17}, {GroupID: groupB.ID, Priority: 39},
	}))
	t.Cleanup(func() {
		_, _ = integrationDB.Exec(`DELETE FROM scheduler_outbox WHERE account_id = $1`, account.ID)
		_, _ = integrationDB.Exec(`DELETE FROM accounts WHERE id = $1`, account.ID)
		_, _ = integrationDB.Exec(`DELETE FROM groups WHERE id IN ($1, $2)`, groupA.ID, groupB.ID)
	})
	require.NoError(t, repo.BindGroups(ctx, account.ID, []int64{groupA.ID, groupB.ID}))
	var priority int
	require.NoError(t, integrationDB.QueryRow(`SELECT priority FROM account_groups WHERE account_id = $1 AND group_id = $2`, account.ID, groupB.ID).Scan(&priority))
	require.Equal(t, 2, priority, "existing BindGroups overwrites even an unchanged requested group's priority")
}

func TestLegacyScopedGroupUpdateTouchesAccountRow(t *testing.T) {
	pool := newAccountPoolTest(t)
	id := pool.account(pool.a, pool.b)
	before := pool.accountDigest(id)
	principal := &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{{
		Permissions: []string{"accounts.groups"}, GroupIDs: []int64{pool.a}, AccountTypes: []string{service.AccountTypeAPIKey},
	}}}}
	ctx := adminaccess.WithPrincipal(context.Background(), principal)
	input := map[string]json.RawMessage{"group_ids": json.RawMessage("[]")}
	api := pool.key(pool.a).api.(service.ScopedAdminAccounts)
	_, err := api.ScopedAdminWrite(ctx, id, "", input, nil)
	require.NoError(t, err)
	pool.requireRelations(id, map[int64]int{pool.b: 18})
	require.NotEqual(t, before, pool.accountDigest(id), "legacy group-only operation also writes the accounts row")
}

func TestAccountPoolRelationshipsAtomicAndScoped(t *testing.T) {
	pool := newAccountPoolTest(t)
	oneGroup := pool.key(pool.a)
	bothGroups := pool.key(pool.a, pool.b)
	other := pool.account(pool.a)
	shared := pool.account(pool.a, pool.b)
	initial := pool.accountDigest(shared)
	var originalCreatedAt time.Time
	require.NoError(t, integrationDB.QueryRow(`SELECT created_at FROM account_groups WHERE account_id=$1 AND group_id=$2`, shared, pool.b).Scan(&originalCreatedAt))

	priorityA := makePoolChange(shared, pool.a, poolRelation(pool.a, "30"), poolRelation(pool.a, "17"))
	changeA := pool.batch("priority-a", priorityA)
	require.NoError(t, oneGroup.commit(changeA))
	pool.requireRelations(shared, map[int64]int{pool.a: 30, pool.b: 18})
	var preservedCreatedAt time.Time
	require.NoError(t, integrationDB.QueryRow(`SELECT created_at FROM account_groups WHERE account_id=$1 AND group_id=$2`, shared, pool.b).Scan(&preservedCreatedAt))
	require.Equal(t, originalCreatedAt, preservedCreatedAt)
	require.Equal(t, initial, pool.accountDigest(shared))
	pool.requireEvents(shared, 1)
	var payload string
	require.NoError(t, integrationDB.QueryRow(`
		SELECT payload::text FROM scheduler_outbox WHERE account_id=$1 AND event_type=$2`,
		shared, service.SchedulerOutboxEventAccountGroupsChanged).Scan(&payload))
	require.JSONEq(t, fmt.Sprintf(`{"group_ids":[%d]}`, pool.a), payload)

	require.NoError(t, oneGroup.commit(changeA))
	pool.requireEvents(shared, 1)
	conflict := pool.batch("priority-a", makePoolChange(shared, pool.a, poolRelation(pool.a, "31"), poolRelation(pool.a, "30")))
	require.ErrorIs(t, oneGroup.commit(conflict), service.ErrAccountPoolConflict)

	// Mix update, delete, add and a second account in one batch.
	removeAAndUpdateB := service.AccountPoolAccount{
		AccountID: shared, RequiredGroupID: pool.a,
		Expected: []service.AccountPoolRelationship{poolRelation(pool.a, "30"), poolRelation(pool.b, "18")},
		Edits:    []service.AccountPoolRelationship{poolRelation(pool.a, "null"), poolRelation(pool.b, "21")},
	}
	addB := makePoolChange(other, pool.a, poolRelation(pool.b, "78"))
	mixed := pool.batch("mixed", addB, removeAAndUpdateB)
	require.ErrorIs(t, oneGroup.commit(mixed), service.ErrAccountPoolScopeDenied)
	require.ErrorIs(t, pool.key(pool.b).commit(mixed), service.ErrAccountPoolScopeDenied)
	pool.requireRelations(shared, map[int64]int{pool.a: 30, pool.b: 18})
	pool.requireRelations(other, map[int64]int{pool.a: 17})
	pool.requireEvents(shared, 1)
	pool.requireEvents(other, 0)

	require.NoError(t, bothGroups.commit(mixed))
	pool.requireRelations(shared, map[int64]int{pool.b: 21})
	pool.requireRelations(other, map[int64]int{pool.a: 17, pool.b: 78})
	require.Equal(t, initial, pool.accountDigest(shared))
	pool.requireEvents(shared, 2)
	pool.requireEvents(other, 1)
	// Replay is order independent and succeeds even though the original
	// authorization anchor was removed by the first committed request.
	require.NoError(t, bothGroups.commit(pool.batch("mixed", removeAAndUpdateB, addB)))
	pool.requireEvents(shared, 2)
	pool.requireEvents(other, 1)

	// An already approved anchor removed by another action cannot be replaced
	// by a different membership, even if the Relay credential covers both.
	unanchored := pool.batch("stale-anchor", makePoolChange(shared, pool.a, poolRelation(pool.b, "22"), poolRelation(pool.b, "21")))
	require.ErrorIs(t, bothGroups.commit(unanchored), service.ErrAccountPoolStale)
	hidden := pool.batch("hidden-account", makePoolChange(shared, pool.a, poolRelation(pool.a, "22")))
	require.ErrorIs(t, oneGroup.commit(hidden), service.ErrAccountPoolScopeDenied)

	wrongPriority := makePoolChange(shared, pool.b, poolRelation(pool.b, "22"), poolRelation(pool.b, "20"))
	earlyChange := makePoolChange(other, pool.a, poolRelation(pool.a, "31"), poolRelation(pool.a, "17"))
	require.ErrorIs(t, bothGroups.commit(pool.batch("stale", earlyChange, wrongPriority)), service.ErrAccountPoolStale)
	pool.requireRelations(other, map[int64]int{pool.a: 17, pool.b: 78})
	pool.requireEvents(other, 1)

	last := makePoolChange(shared, pool.b, poolRelation(pool.b, "null"), poolRelation(pool.b, "21"))
	require.ErrorIs(t, bothGroups.commit(pool.batch("last-link", last)), service.ErrAccountPoolScopeDenied)
	pool.requireRelations(shared, map[int64]int{pool.b: 21})
	pool.requireEvents(shared, 2)

	noChange := makePoolChange(shared, pool.b, poolRelation(pool.b, "21"), poolRelation(pool.b, "21"))
	require.NoError(t, bothGroups.commit(pool.batch("no-change", noChange)))
	pool.requireEvents(shared, 2)
}

func TestAccountPoolRelationshipsRollbackAndConcurrentReplay(t *testing.T) {
	pool := newAccountPoolTest(t)
	credential := pool.key(pool.a, pool.b)
	first := pool.account(pool.a)
	second := pool.account(pool.a)
	batch := pool.batch("retry-after-rollback",
		makePoolChange(first, pool.a, poolRelation(pool.b, "91")),
		makePoolChange(second, pool.a, poolRelation(pool.b, "92")),
	)
	trigger := fmt.Sprintf("reject_pool_outbox_%d", second)
	_, err := integrationDB.Exec(fmt.Sprintf(`
		CREATE FUNCTION %[1]s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'isolated outbox write failure'; END $$;
		CREATE TRIGGER %[1]s BEFORE INSERT ON scheduler_outbox FOR EACH ROW
		WHEN (NEW.account_id = %[2]d) EXECUTE FUNCTION %[1]s()
	`, trigger, second))
	require.NoError(t, err)
	cleanup := func() error {
		_, err := integrationDB.Exec(fmt.Sprintf("DROP TRIGGER IF EXISTS %[1]s ON scheduler_outbox; DROP FUNCTION IF EXISTS %[1]s()", trigger))
		return err
	}
	t.Cleanup(func() { _ = cleanup() })
	require.ErrorContains(t, credential.commit(batch), "isolated outbox write failure")
	for _, id := range []int64{first, second} {
		pool.requireRelations(id, map[int64]int{pool.a: 17})
		pool.requireEvents(id, 0)
	}
	require.NoError(t, cleanup())

	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { results <- credential.commit(batch) })
	}
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	pool.requireRelations(first, map[int64]int{pool.a: 17, pool.b: 91})
	pool.requireRelations(second, map[int64]int{pool.a: 17, pool.b: 92})
	pool.requireEvents(first, 1)
	pool.requireEvents(second, 1)

	_, err = integrationDB.Exec(`UPDATE scoped_admin_api_keys SET updated_at=clock_timestamp(), enabled=false WHERE id=$1`,
		adminaccess.FromContext(credential.ctx).KeyID)
	require.NoError(t, err)
	require.ErrorIs(t, credential.commit(batch), service.ErrAccountPoolScopeDenied)
}

func TestAccountPoolRelationshipsSerializesWithLegacyRebind(t *testing.T) {
	pool := newAccountPoolTest(t)
	credential := pool.key(pool.a, pool.b)
	id := pool.account(pool.a, pool.b)
	legacy := testEntTx(t)
	legacyCtx := dbent.NewTxContext(context.Background(), legacy)
	require.NoError(t, pool.repo.BindGroups(legacyCtx, id, []int64{pool.b, pool.a}))

	approved := pool.batch("raced-legacy-update", makePoolChange(id, pool.a, poolRelation(pool.a, "80"), poolRelation(pool.a, "17")))
	done := make(chan error, 1)
	go func() { done <- credential.commit(approved) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := integrationDB.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE pid <> pg_backend_pid() AND wait_event_type = 'Lock'
			  AND query LIKE '%FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR UPDATE%')`).Scan(&waiting)
		return err == nil && waiting
	}, 2*time.Second, 10*time.Millisecond)
	require.NoError(t, legacy.Commit())
	require.ErrorIs(t, <-done, service.ErrAccountPoolStale)
	pool.requireRelations(id, map[int64]int{pool.a: 2, pool.b: 1})

	refreshed := pool.batch("refreshed", makePoolChange(id, pool.a, poolRelation(pool.a, "80"), poolRelation(pool.a, "2")))
	require.NoError(t, credential.commit(refreshed))
	pool.requireRelations(id, map[int64]int{pool.a: 80, pool.b: 1})
	require.NoError(t, pool.repo.BindGroups(context.Background(), id, []int64{pool.a, pool.b}))
	pool.requireRelations(id, map[int64]int{pool.a: 1, pool.b: 2})
}

func TestAccountPoolRelationshipsSerializesWithLegacyTupleDeletion(t *testing.T) {
	pool := newAccountPoolTest(t)
	credential := pool.key(pool.a, pool.b)
	id := pool.account(pool.a, pool.b)
	legacy := testEntTx(t)
	legacyRepo := newAccountRepositoryWithSQL(legacy.Client(), legacy.Client(), nil)
	require.NoError(t, legacyRepo.RemoveFromGroup(context.Background(), id, pool.a))

	approved := pool.batch("raced-legacy-delete", makePoolChange(id, pool.a, poolRelation(pool.b, "80"), poolRelation(pool.b, "18")))
	done := make(chan error, 1)
	go func() { done <- credential.commit(approved) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := integrationDB.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE pid <> pg_backend_pid() AND wait_event_type = 'Lock'
			  AND query LIKE '%"account_groups"%' AND query LIKE '%FOR UPDATE%')`).Scan(&waiting)
		return err == nil && waiting
	}, 2*time.Second, 10*time.Millisecond)
	require.NoError(t, legacy.Commit())
	require.ErrorIs(t, <-done, service.ErrAccountPoolStale)
	pool.requireRelations(id, map[int64]int{pool.b: 18})
	pool.requireEvents(id, 1) // Only the legacy deletion published an event.
}

func TestAccountPoolRelationshipsCompareGroupCountAcrossAccounts(t *testing.T) {
	pool := newAccountPoolTest(t)
	credential := pool.keyWithCapacity(pool.a, pool.a)
	withoutCapacity := pool.key(pool.a)
	first := pool.account(pool.a, pool.b)
	second := pool.account(pool.a, pool.b)
	// Legacy mixed-platform memberships can coexist. Only native-platform
	// non-deleted accounts contribute to the reviewed group count.
	otherPlatform := pool.accountForPlatform(service.PlatformAnthropic, pool.a)
	expected := int64(2)
	makeRemoval := func(key string, id int64) service.AccountPoolBatch {
		batch := pool.batch(key, makePoolChange(id, pool.a, poolRelation(pool.a, "null"), poolRelation(pool.a, "17")))
		batch.ExpectedPoolCounts = []service.AccountPoolCount{{GroupID: pool.a, AccountCount: &expected}}
		return batch
	}
	removeFirst := makeRemoval("guarded-first", first)
	removeSecond := makeRemoval("guarded-second", second)
	require.ErrorIs(t, withoutCapacity.commit(removeFirst), service.ErrAccountPoolScopeDenied)

	start := make(chan struct{})
	results := make(chan error, 2)
	for _, batch := range []service.AccountPoolBatch{removeFirst, removeSecond} {
		go func() {
			<-start
			results <- credential.commit(batch)
		}()
	}
	close(start)
	firstResult, secondResult := <-results, <-results
	if firstResult != nil {
		firstResult, secondResult = secondResult, firstResult
	}
	require.NoError(t, firstResult)
	require.ErrorIs(t, secondResult, service.ErrAccountPoolStale)
	var remaining int
	require.NoError(t, integrationDB.QueryRow(`
		SELECT COUNT(*) FROM account_groups WHERE group_id=$1 AND account_id IN ($2, $3)`, pool.a, first, second).Scan(&remaining))
	require.Equal(t, 1, remaining)
	pool.requireRelations(otherPlatform, map[int64]int{pool.a: 17})
	require.NoError(t, integrationDB.QueryRow(`
		SELECT COUNT(*) FROM scheduler_outbox WHERE event_type=$1 AND account_id IN ($2, $3)`,
		service.SchedulerOutboxEventAccountGroupsChanged, first, second).Scan(&remaining))
	require.Equal(t, 1, remaining)
}

type accountPoolTest struct {
	t    *testing.T
	repo *accountRepository
	a, b int64
}

func newAccountPoolTest(t *testing.T) accountPoolTest {
	t.Helper()
	client := testEntClient(t)
	newGroup := func(suffix string) int64 {
		group, err := client.Group.Create().SetName(t.Name() + "-" + suffix).SetPlatform(service.PlatformOpenAI).Save(context.Background())
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = integrationDB.Exec(`DELETE FROM groups WHERE id=$1`, group.ID) })
		return group.ID
	}
	return accountPoolTest{t: t, repo: newAccountRepositoryWithSQL(client, integrationDB, nil), a: newGroup("a"), b: newGroup("b")}
}

func (p accountPoolTest) account(groups ...int64) int64 {
	p.t.Helper()
	return p.accountForPlatform(service.PlatformOpenAI, groups...)
}

func (p accountPoolTest) accountForPlatform(platform string, groups ...int64) int64 {
	p.t.Helper()
	account := &service.Account{Name: p.t.Name(), Platform: platform, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "isolated-fixture"}}
	relationships := make([]service.AccountGroup, len(groups))
	for i, groupID := range groups {
		relationships[i] = service.AccountGroup{GroupID: groupID, Priority: i + 17}
	}
	require.NoError(p.t, p.repo.CreateWithAccountGroups(context.Background(), account, relationships))
	p.t.Cleanup(func() {
		_, _ = integrationDB.Exec(`DELETE FROM scheduler_outbox WHERE account_id=$1`, account.ID)
		_, _ = integrationDB.Exec(`DELETE FROM accounts WHERE id=$1`, account.ID)
	})
	return account.ID
}

type accountPoolTestCredential struct {
	ctx context.Context
	api service.ScopedAccountPool
}

func (c accountPoolTestCredential) commit(batch service.AccountPoolBatch) error {
	return c.api.CommitAccountPoolRelationships(c.ctx, batch)
}

func (p accountPoolTest) key(groups ...int64) accountPoolTestCredential {
	p.t.Helper()
	return p.keyWithCapacity(0, groups...)
}

func (p accountPoolTest) keyWithCapacity(capacityGroup int64, groups ...int64) accountPoolTestCredential {
	p.t.Helper()
	ctx := context.Background()
	client := testEntClient(p.t)
	user := mustCreateUser(p.t, client, &service.User{Role: service.RoleAdmin})
	policy := adminaccess.Policy{}
	for _, groupID := range groups {
		policy.Rules = append(policy.Rules, adminaccess.Rule{
			Permissions: []string{adminaccess.AccountPoolWrite}, GroupIDs: []int64{groupID},
			Platforms: []string{service.PlatformOpenAI}, AccountTypes: []string{service.AccountTypeAPIKey},
		})
	}
	if capacityGroup != 0 {
		policy.Rules = append(policy.Rules, adminaccess.Rule{
			Permissions: []string{"groups.capacity.read"}, GroupIDs: []int64{capacityGroup}, Platforms: []string{service.PlatformOpenAI},
		})
	}
	keys := NewScopedAdminKeyRepository(integrationDB)
	settings := service.NewSettingService(nil, nil)
	settings.SetScopedAdminKeyRepository(keys)
	key, item, err := settings.CreateScopedAdminKey(ctx, service.ScopedAdminKeyInput{Name: "Isolated account pool", Enabled: true, Policy: policy}, user.ID)
	require.NoError(p.t, err)
	p.t.Cleanup(func() {
		_, _ = integrationDB.Exec(`DELETE FROM idempotency_records WHERE scope=$1`, "admin.account_pool:"+item.ID)
		_, _ = integrationDB.Exec(`DELETE FROM scoped_admin_api_keys WHERE id=$1`, item.ID)
		_, _ = integrationDB.Exec(`DELETE FROM users WHERE id=$1`, user.ID)
	})
	authenticated, err := settings.AuthenticateScopedAdminKey(ctx, key, "127.0.0.1")
	require.NoError(p.t, err)
	principal := &adminaccess.Principal{KeyID: authenticated.ID, KeyUpdatedAt: authenticated.UpdatedAt, CreatorID: user.ID, Policy: policy}
	admin := service.NewAdminService(nil, nil, NewAdminGroupRepository(client, integrationDB), p.repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, client, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	return accountPoolTestCredential{ctx: adminaccess.WithPrincipal(ctx, principal), api: admin.(service.ScopedAccountPool)}
}

func (p accountPoolTest) requireRelations(account int64, expected map[int64]int) {
	p.t.Helper()
	ctx := context.Background()
	actual := map[int64]int{}
	rows, err := integrationDB.QueryContext(ctx, `SELECT group_id, priority FROM account_groups WHERE account_id=$1`, account)
	require.NoError(p.t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var priority int
		require.NoError(p.t, rows.Scan(&id, &priority))
		actual[id] = priority
	}
	require.NoError(p.t, rows.Err())
	require.Equal(p.t, expected, actual)
}

func (p accountPoolTest) accountDigest(account int64) string {
	p.t.Helper()
	var digest string
	require.NoError(p.t, integrationDB.QueryRow(`SELECT md5(row_to_json(a)::text) FROM accounts a WHERE id=$1`, account).Scan(&digest))
	return digest
}

func (p accountPoolTest) requireEvents(account int64, expected int) {
	p.t.Helper()
	var count int
	require.NoError(p.t, integrationDB.QueryRow(`SELECT count(*) FROM scheduler_outbox WHERE account_id=$1 AND event_type=$2`, account, service.SchedulerOutboxEventAccountGroupsChanged).Scan(&count))
	require.Equal(p.t, expected, count)
}

func (p accountPoolTest) batch(key string, accounts ...service.AccountPoolAccount) service.AccountPoolBatch {
	return service.AccountPoolBatch{Platform: service.PlatformOpenAI, OperationKey: key, Accounts: accounts}
}

func poolRelation(id int64, priority string) service.AccountPoolRelationship {
	return service.AccountPoolRelationship{GroupID: id, Priority: json.RawMessage(priority)}
}

func makePoolChange(account, anchor int64, edit service.AccountPoolRelationship, expected ...service.AccountPoolRelationship) service.AccountPoolAccount {
	return service.AccountPoolAccount{
		AccountID: account, RequiredGroupID: anchor,
		Expected: append([]service.AccountPoolRelationship{}, expected...),
		Edits:    []service.AccountPoolRelationship{edit},
	}
}
