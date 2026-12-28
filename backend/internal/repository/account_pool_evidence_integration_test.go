//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestDurableAccountPoolEvidenceSurvivesKeyRotationAndReceiptCleanup(t *testing.T) {
	ctx := context.Background()
	pool := newAccountPoolTest(t)
	target := pool.account(pool.a, pool.b)
	credential := pool.key(pool.a)
	batch := pool.batch("durable-commit", makePoolChange(target, pool.a, poolRelation(pool.a, "42"), poolRelation(pool.a, "17")))
	batch, evidence := durablePoolFixture(t, pool, credential, batch)
	require.NoError(t, credential.commit(batch))
	_, err := integrationDB.ExecContext(ctx, `
		DELETE FROM idempotency_records WHERE scope = $1 AND idempotency_key_hash = $2`,
		accountPoolReceiptScope(evidence.RelayKeyID), service.HashIdempotencyKey(evidence.OperationKey))
	require.NoError(t, err)

	// A later use of the same key cannot repeat the operation after ordinary
	// idempotency cleanup, even if the prior relationship state returns.
	require.NoError(t, credential.commit(batch))
	require.ErrorIs(t, credential.commit(withoutDurablePoolReceipt(batch)), service.ErrAccountPoolConflict)
	pool.requireEvents(target, 1)
	pool.requireRelations(target, map[int64]int{pool.a: 42, pool.b: 18})
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(credential.ctx, evidence.AuthorityID, evidence.OperationKey), service.ErrAccountPoolReceiptUnknown)

	settings := service.NewSettingService(nil, nil)
	settings.SetScopedAdminKeyRepository(NewScopedAdminKeyRepository(integrationDB))
	_, _, err = settings.RotateScopedAdminKey(ctx, evidence.RelayKeyID)
	require.NoError(t, err)
	require.ErrorIs(t, pool.repo.LookupAccountPoolReceipt(credential.ctx, evidence.AuthorityID, evidence.OperationKey), service.ErrAccountPoolScopeDenied)
	_, err = pool.repo.LookupAccountPoolEvidence(credential.ctx, evidence)
	require.ErrorIs(t, err, service.ErrAccountPoolScopeDenied)

	found, err := pool.repo.LookupAccountPoolEvidence(ctx, evidence)
	require.NoError(t, err)
	evidence.Status = service.AccountPoolOutcomeCommitted
	require.Equal(t, evidence, found)
	mismatched := evidence
	mismatched.RequestSHA256 = service.HashIdempotencyKey("different request bytes")
	_, err = pool.repo.LookupAccountPoolEvidence(ctx, mismatched)
	require.ErrorIs(t, err, service.ErrAccountPoolReceiptUnknown)
	mismatched = evidence
	mismatched.AuthorityID = "b720e390-7704-4831-a091-546725eeb85c"
	_, err = pool.repo.LookupAccountPoolEvidence(ctx, mismatched)
	require.ErrorIs(t, err, service.ErrAccountPoolAuthorityMismatch)
}

func TestDurableAccountPoolEvidenceSealsConfirmedRollback(t *testing.T) {
	pool := newAccountPoolTest(t)
	target := pool.account(pool.a, pool.b)
	subs, sub := createAccountPoolSubscription(t, pool.a, service.SubscriptionStatusExpired, time.Now().Add(-time.Hour))
	writer := testEntTx(t)
	writerCtx := dbent.NewTxContext(context.Background(), writer)
	require.NoError(t, subs.UpdateNotes(writerCtx, sub.ID, "isolated admin update"))

	credential := pool.key(pool.a)
	batch := pool.batch("durable-lock-conflict", makePoolChange(target, pool.a, poolRelation(pool.a, "null"), poolRelation(pool.a, "17")))
	batch, evidence := durablePoolFixture(t, pool, credential, batch)

	err := credential.commit(batch)
	require.ErrorIs(t, err, service.ErrAccountPoolNotCommitted)
	evidence.Status = service.AccountPoolOutcomeNotCommitted
	require.Equal(t, evidence.Metadata(), infraerrors.FromError(err).Metadata)
	pool.requireRelations(target, map[int64]int{pool.a: 17, pool.b: 18})
	pool.requireEvents(target, 0)

	known, err := pool.repo.LookupAccountPoolEvidence(context.Background(), evidence)
	require.NoError(t, err)
	require.Equal(t, evidence, known)

	require.NoError(t, writer.Commit())
	require.ErrorIs(t, credential.commit(batch), service.ErrAccountPoolNotCommitted)
	require.ErrorIs(t, credential.commit(withoutDurablePoolReceipt(batch)), service.ErrAccountPoolConflict)
	pool.requireRelations(target, map[int64]int{pool.a: 17, pool.b: 18})
	pool.requireEvents(target, 0)

	fresh := pool.batch("durable-new-approved-operation", batch.Accounts...)
	fresh, _ = durablePoolFixture(t, pool, credential, fresh)
	require.NoError(t, credential.commit(fresh))
	pool.requireRelations(target, map[int64]int{pool.b: 18})
	pool.requireEvents(target, 1)
}

func TestDurableAccountPoolEvidenceLeavesCommitErrorUnknown(t *testing.T) {
	ctx := context.Background()
	pool := newAccountPoolTest(t)
	target := pool.account(pool.a, pool.b)
	credential := pool.key(pool.a)
	batch := pool.batch("durable-commit-response-error",
		makePoolChange(target, pool.a, poolRelation(pool.a, "42"), poolRelation(pool.a, "17")),
	)
	batch, evidence := durablePoolFixture(t, pool, credential, batch)

	// Surface the same SQLSTATE at COMMIT that a normal write lock conflict
	// uses. Once COMMIT is attempted, the route must leave the result unknown.
	trigger := fmt.Sprintf("account_pool_test_commit_%d", target)
	_, err := integrationDB.ExecContext(ctx, fmt.Sprintf(`
		CREATE FUNCTION %[1]s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION USING ERRCODE = '55P03', MESSAGE = 'isolated commit error'; END $$;
		CREATE CONSTRAINT TRIGGER %[1]s AFTER INSERT ON account_pool_operation_outcomes
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
		WHEN (NEW.operation_key_hash = '%[2]s') EXECUTE FUNCTION %[1]s()
	`, trigger, service.HashIdempotencyKey(evidence.OperationKey)))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = integrationDB.Exec(fmt.Sprintf("DROP TRIGGER IF EXISTS %[1]s ON account_pool_operation_outcomes; DROP FUNCTION IF EXISTS %[1]s()", trigger))
	})

	err = credential.commit(batch)
	require.ErrorContains(t, err, "isolated commit error")
	require.NotErrorIs(t, err, service.ErrAccountPoolNotCommitted)
	_, err = pool.repo.LookupAccountPoolEvidence(ctx, evidence)
	require.ErrorIs(t, err, service.ErrAccountPoolReceiptUnknown)
	pool.requireRelations(target, map[int64]int{pool.a: 17, pool.b: 18})
	pool.requireEvents(target, 0)
}

func durablePoolFixture(t *testing.T, pool accountPoolTest, credential accountPoolTestCredential, batch service.AccountPoolBatch) (service.AccountPoolBatch, service.AccountPoolEvidence) {
	t.Helper()
	authorityID, err := pool.repo.AccountPoolAuthorityID(context.Background())
	require.NoError(t, err)
	batch.AuthorityID = authorityID
	batch.DurableReceipt = true
	body, err := json.Marshal(batch)
	require.NoError(t, err)
	batch.RequestSHA256 = service.HashIdempotencyKey(string(body))
	evidence := service.AccountPoolEvidence{
		AuthorityID: authorityID, OperationKey: batch.OperationKey,
		RelayKeyID: adminaccess.FromContext(credential.ctx).KeyID, RequestSHA256: batch.RequestSHA256,
	}
	t.Cleanup(func() {
		_, _ = integrationDB.Exec(`DELETE FROM account_pool_operation_outcomes WHERE relay_key_id = $1 AND operation_key_hash = $2`,
			evidence.RelayKeyID, service.HashIdempotencyKey(evidence.OperationKey))
	})
	return batch, evidence
}

func withoutDurablePoolReceipt(batch service.AccountPoolBatch) service.AccountPoolBatch {
	batch.DurableReceipt = false
	batch.RequestSHA256 = ""
	return batch
}
