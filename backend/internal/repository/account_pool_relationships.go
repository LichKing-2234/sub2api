package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *accountRepository) CommitAccountPoolRelationships(ctx context.Context, batch service.AccountPoolBatch) error {
	principal := restrictedAccountPoolPrincipal(ctx)
	if principal == nil {
		return service.ErrAccountPoolScopeDenied
	}
	if err := batch.Normalize(); err != nil {
		return err
	}
	// Read committed takes a fresh snapshot after each lock. Bound waits if a
	// legacy writer holds a join/FK lock in the opposite order.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := r.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	client := tx.Client()
	if _, err := client.ExecContext(ctx, "SET LOCAL lock_timeout = '3s'"); err != nil {
		return err
	}

	if batch.AuthorityID != "" {
		if _, err := fetchAccountPoolAuthorityID(ctx, client, batch.AuthorityID, true); err != nil {
			return err
		}
	}
	evidence := service.AccountPoolEvidence{
		AuthorityID: batch.AuthorityID, OperationKey: batch.OperationKey,
		RelayKeyID: principal.KeyID, RequestSHA256: batch.RequestSHA256,
	}
	// All submissions sharing the existing idempotency namespace participate,
	// including legacy requests, so a durable terminal result cannot be passed.
	if _, err := client.ExecContext(ctx, `
		SELECT pg_advisory_xact_lock(hashtextextended('scoped_admin_account_pool_operation:' || $1 || ':' || $2, 0))
	`, principal.KeyID, service.HashIdempotencyKey(batch.OperationKey)); err != nil {
		return err
	}
	found, err := findAccountPoolEvidence(ctx, client, principal.KeyID, batch.OperationKey)
	if err != nil {
		return err
	}
	if found != nil {
		if !batch.DurableReceipt || !matchesAccountPoolEvidence(found, evidence) {
			return service.ErrAccountPoolConflict
		}
		if err := validateAccountPoolCountScope(principal.Policy, batch); err != nil {
			return err
		}
		if _, _, err := authorizeAccountPoolTargets(ctx, client, principal.Policy, batch); err != nil {
			return err
		}
		if err := verifyAccountPoolCredential(ctx, client, principal, true); err != nil {
			return err
		}
		if found.Status == service.AccountPoolOutcomeNotCommitted {
			return service.ErrAccountPoolNotCommitted.WithMetadata(found.Metadata())
		}
		return tx.Commit()
	}
	if !batch.DurableReceipt {
		if err := applyAccountPoolBatch(ctx, client, principal, batch); err != nil {
			return err
		}
		return tx.Commit()
	}
	if _, err := client.ExecContext(ctx, "SAVEPOINT account_pool_changes"); err != nil {
		return err
	}
	err = applyAccountPoolBatch(ctx, client, principal, batch)
	if err != nil {
		definitive := accountPoolDefinitiveError(err)
		if definitive == nil {
			return err
		}
		if _, rollbackErr := client.ExecContext(ctx, "ROLLBACK TO SAVEPOINT account_pool_changes"); rollbackErr != nil {
			return rollbackErr
		}
		if credentialErr := verifyAccountPoolCredential(ctx, client, principal, true); credentialErr != nil {
			return credentialErr
		}
		evidence.Status = service.AccountPoolOutcomeNotCommitted
		if recordErr := recordAccountPoolEvidence(ctx, client, evidence); recordErr != nil {
			return recordErr
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return commitErr
		}
		return definitive.WithMetadata(evidence.Metadata())
	}
	evidence.Status = service.AccountPoolOutcomeCommitted
	if err := recordAccountPoolEvidence(ctx, client, evidence); err != nil {
		return err
	}
	return tx.Commit()
}

func applyAccountPoolBatch(ctx context.Context, client *dbent.Client, principal *adminaccess.Principal, batch service.AccountPoolBatch) error {
	idempotency, record, replay, err := reserveAccountPoolOperation(ctx, client, principal.KeyID, batch)
	if err != nil {
		return err
	}
	if replay && batch.DurableReceipt {
		// A TTL-bound receipt alone cannot attest the original wire digest.
		return service.ErrAccountPoolUnavailable
	}
	if err := validateAccountPoolCountScope(principal.Policy, batch); err != nil {
		return err
	}
	for _, count := range batch.ExpectedPoolCounts {
		if !replay {
			// Competing guarded batches wait before locking their accounts.
			// Tuple and FK locks below also cover legacy relationship writers.
			if _, err := client.ExecContext(ctx, `
				SELECT pg_advisory_xact_lock(hashtextextended('scoped_admin_account_pool_group:' || $1::text, 0))
			`, count.GroupID); err != nil {
				return err
			}
		}
	}
	targets, groupIDs, err := authorizeAccountPoolTargets(ctx, client, principal.Policy, batch)
	if err != nil {
		return err
	}
	changed := make(map[int64][]int64)
	var removalGroupIDs []int64
	if !replay {
		removalGroupIDs = accountPoolRemovalGroups(batch)
		if err := validateAccountPoolGroups(ctx, client, batch, groupIDs, len(removalGroupIDs) > 0); err != nil {
			return err
		}
		for _, account := range batch.Accounts {
			groups, err := applyAccountPoolRelationships(ctx, client, principal.Policy, targets[account.AccountID], account)
			if err != nil {
				return err
			}
			if len(groups) > 0 {
				changed[account.AccountID] = groups
			}
		}
		// The receipt is queryable only for a source-bound submission and
		// under the original verified credential version.
		var receipt []byte
		if batch.AuthorityID != "" {
			receipt, err = json.Marshal(accountPoolReceiptBinding{
				AuthorityID: batch.AuthorityID, KeyUpdatedAt: principal.KeyUpdatedAt,
			})
			if err != nil {
				return err
			}
		}
		if err := idempotency.MarkSucceeded(ctx, record.ID, http.StatusOK, string(receipt), time.Now().Add(service.DefaultWriteIdempotencyTTL())); err != nil {
			return err
		}
	}
	if err := verifyAccountPoolCredential(ctx, client, principal, true); err != nil {
		return err
	}
	if err := guardAccountPoolSubscriptions(ctx, client, batch.Platform, removalGroupIDs); err != nil {
		return err
	}
	for _, account := range batch.Accounts {
		if groups := changed[account.AccountID]; len(groups) > 0 {
			if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountGroupsChanged, &account.AccountID, nil, buildSchedulerGroupPayload(groups)); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateAccountPoolCountScope(policy adminaccess.Policy, batch service.AccountPoolBatch) error {
	for _, count := range batch.ExpectedPoolCounts {
		if !policy.AllowsGroupConfig("groups.capacity.read", count.GroupID, batch.Platform) {
			return service.ErrAccountPoolScopeDenied
		}
	}
	return nil
}

func reserveAccountPoolOperation(ctx context.Context, client *dbent.Client, keyID string, batch service.AccountPoolBatch) (*idempotencyRepository, *service.IdempotencyRecord, bool, error) {
	fingerprint, err := service.BuildIdempotencyFingerprint("POST", adminaccess.AccountPoolBatchPath, keyID, batch)
	if err != nil {
		return nil, nil, false, err
	}
	store := &idempotencyRepository{sql: client}
	record := &service.IdempotencyRecord{
		Scope:              accountPoolReceiptScope(keyID),
		IdempotencyKeyHash: service.HashIdempotencyKey(batch.OperationKey),
		RequestFingerprint: fingerprint,
		Status:             service.IdempotencyStatusProcessing,
		ExpiresAt:          time.Now().Add(service.DefaultWriteIdempotencyTTL()),
	}
	inserted, err := store.CreateProcessing(ctx, record)
	if err != nil || inserted {
		return store, record, false, err
	}
	existing, err := store.GetByScopeAndKeyHash(ctx, record.Scope, record.IdempotencyKeyHash)
	if err != nil {
		return nil, nil, false, err
	}
	if existing == nil || existing.Status != service.IdempotencyStatusSucceeded {
		return nil, nil, false, service.ErrAccountPoolUnavailable
	}
	if existing.RequestFingerprint != fingerprint {
		return nil, nil, false, service.ErrAccountPoolConflict
	}
	return store, existing, true, nil
}

// Accounts are locked in ascending ID order, before group and relationship
// rows. FOR UPDATE also conflicts with the key-share lock taken by the
// immediate account_groups.account_id foreign key on legacy inserts.
func authorizeAccountPoolTargets(ctx context.Context, client *dbent.Client, policy adminaccess.Policy, batch service.AccountPoolBatch) (map[int64]adminaccess.Account, []int64, error) {
	targets := make(map[int64]adminaccess.Account, len(batch.Accounts))
	var groupIDs []int64
	for _, account := range batch.Accounts {
		var platform, kind string
		var shadow bool
		err := scanSingleRow(ctx, client, `
			SELECT platform, type, parent_account_id IS NOT NULL
			FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
			[]any{account.AccountID}, &platform, &kind, &shadow)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, service.ErrAccountPoolScopeDenied
		}
		if err != nil {
			return nil, nil, err
		}
		if platform != batch.Platform || shadow ||
			!allowsAccountPoolGroup(policy, platform, kind, account.RequiredGroupID) {
			return nil, nil, service.ErrAccountPoolScopeDenied
		}
		for _, edit := range account.Edits {
			if !allowsAccountPoolGroup(policy, platform, kind, edit.GroupID) {
				return nil, nil, service.ErrAccountPoolScopeDenied
			}
			groupIDs = append(groupIDs, edit.GroupID)
		}
		var hasShadows bool
		err = scanSingleRow(ctx, client, `
			SELECT EXISTS (SELECT 1 FROM accounts
			WHERE parent_account_id = $1 AND deleted_at IS NULL)`,
			[]any{account.AccountID}, &hasShadows)
		if err != nil {
			return nil, nil, err
		}
		if hasShadows {
			return nil, nil, service.ErrAccountPoolScopeDenied
		}
		targets[account.AccountID] = adminaccess.Account{ID: account.AccountID, Platform: platform, Type: kind}
		groupIDs = append(groupIDs, account.RequiredGroupID)
	}
	return targets, uniquePositiveInt64s(groupIDs), nil
}

func allowsAccountPoolGroup(policy adminaccess.Policy, platform, kind string, groupID int64) bool {
	// Evaluate the explicit target under one complete rule. The real anchor
	// membership is proved separately under its join-row lock, so a move can
	// be authorized by separate source and destination rules.
	resource := adminaccess.Account{Platform: platform, Type: kind, GroupIDs: []int64{groupID}}
	return policy.AllowsGroup(adminaccess.AccountPoolWrite, resource, groupID)
}

// A removal with an expected binding must delete that relation or fail its
// compare-and-set. Removing an expected-absent link cannot change the pool.
func accountPoolRemovalGroups(batch service.AccountPoolBatch) []int64 {
	var groups []int64
	for _, account := range batch.Accounts {
		for _, edit := range account.Edits {
			if string(edit.Priority) == "null" && slices.ContainsFunc(account.Expected, func(expected service.AccountPoolRelationship) bool {
				return expected.GroupID == edit.GroupID
			}) {
				groups = append(groups, edit.GroupID)
			}
		}
	}
	groups = uniquePositiveInt64s(groups)
	slices.Sort(groups)
	return groups
}

func validateAccountPoolGroups(ctx context.Context, client *dbent.Client, batch service.AccountPoolBatch, groupIDs []int64, hasRemovals bool) error {
	// The exclusive group lock also conflicts with the immediate group FK
	// check for newly assigned or transferred subscriptions.
	if err := lockLiveGroupRows(ctx, client, groupIDs, hasRemovals); err != nil {
		if errors.Is(err, service.ErrGroupNotFound) {
			return service.ErrAccountPoolStale
		}
		return err
	}
	count, err := client.Group.Query().Where(
		dbgroup.IDIn(groupIDs...), dbgroup.PlatformEQ(batch.Platform), dbgroup.StatusEQ(service.StatusActive),
	).Count(ctx)
	if err != nil {
		return err
	}
	if count != len(groupIDs) {
		return service.ErrAccountPoolInvalid
	}
	for _, expected := range batch.ExpectedPoolCounts {
		if err := verifyAccountPoolCount(ctx, client, batch.Platform, expected); err != nil {
			return err
		}
	}
	return nil
}

func verifyAccountPoolCount(ctx context.Context, client *dbent.Client, platform string, expected service.AccountPoolCount) error {
	actual, err := lockAccountPoolMembershipCount(ctx, client, platform, expected.GroupID)
	if err != nil {
		return err
	}
	if actual != *expected.AccountCount {
		return service.ErrAccountPoolStale
	}
	return nil
}

func lockAccountPoolMembershipCount(ctx context.Context, client *dbent.Client, platform string, groupID int64) (int64, error) {
	// Exclusive group locking blocks inserts at the group FK. Lock all
	// existing join rows against deletes and stabilize platform/deletion
	// state of each existing member. A busy legacy account writer can hold
	// its parent row before asking for the group lock; NOWAIT avoids a cycle.
	var actual int64
	err := scanSingleRow(ctx, client, `
		SELECT COUNT(*) FILTER (WHERE counted)
		FROM (
			SELECT a.deleted_at IS NULL AND a.platform = $2 AS counted
			FROM account_groups ag JOIN accounts a ON a.id = ag.account_id
			WHERE ag.group_id = $1
			ORDER BY ag.account_id
			FOR UPDATE OF ag NOWAIT FOR SHARE OF a NOWAIT
		) AS locked_members`,
		[]any{groupID, platform}, &actual)
	return actual, err
}

func guardAccountPoolSubscriptions(ctx context.Context, client *dbent.Client, platform string, groups []int64) error {
	for _, groupID := range groups {
		remaining, err := lockAccountPoolMembershipCount(ctx, client, platform, groupID)
		if err != nil {
			return err
		}
		if remaining != 0 {
			continue
		}

		// Materialize and consume all rows under lock. An inactive or
		// soft-deleted subscription can renew or restore without an FK check.
		// NOWAIT avoids a lock cycle with writers that lock subscription rows
		// before an account, user, or group row.
		var active bool
		err = scanSingleRow(ctx, client, `
			WITH locked_subscriptions AS MATERIALIZED (
				SELECT status, expires_at, deleted_at
				FROM user_subscriptions WHERE group_id = $1
				ORDER BY id FOR SHARE NOWAIT
			)
			SELECT COALESCE(bool_or(status = $2 AND expires_at > clock_timestamp() AND deleted_at IS NULL), false)
			FROM locked_subscriptions`,
			[]any{groupID, service.SubscriptionStatusActive}, &active)
		if err != nil {
			return err
		}
		if active {
			return service.ErrAccountPoolActiveSubscriptions
		}
	}
	return nil
}

func applyAccountPoolRelationships(ctx context.Context, client *dbent.Client, policy adminaccess.Policy, target adminaccess.Account, account service.AccountPoolAccount) ([]int64, error) {
	// Lock the anchor and existing relations, including unchanged memberships
	// needed to prove the account will remain in a group. Legacy deletes and
	// in-place updates take these same tuple locks.
	current, err := client.AccountGroup.Query().Where(dbaccountgroup.AccountIDEQ(account.AccountID)).
		Order(dbaccountgroup.ByGroupID()).ForUpdate().All(ctx)
	if err != nil {
		return nil, err
	}
	priorities := make(map[int64]int, len(current))
	for _, relationship := range current {
		priorities[relationship.GroupID] = relationship.Priority
	}
	if _, ok := priorities[account.RequiredGroupID]; !ok {
		for _, relationship := range current {
			target.GroupIDs = append(target.GroupIDs, relationship.GroupID)
		}
		if len(target.GroupIDs) == 0 || !policy.AllowsAccount(adminaccess.AccountPoolWrite, target) {
			return nil, service.ErrAccountPoolScopeDenied
		}
		return nil, service.ErrAccountPoolStale
	}
	expected := make(map[int64]int, len(account.Expected))
	for _, relationship := range account.Expected {
		expected[relationship.GroupID], _ = strconv.Atoi(string(relationship.Priority))
	}
	changed := make([]int64, 0, len(account.Edits))
	remaining := len(current)
	for _, edit := range account.Edits {
		before, bound := priorities[edit.GroupID]
		want, expectedBound := expected[edit.GroupID]
		if bound != expectedBound || (bound && before != want) {
			return nil, service.ErrAccountPoolStale
		}
		var priority *int
		if err := json.Unmarshal(edit.Priority, &priority); err != nil {
			return nil, err
		}
		if (!bound && priority == nil) || (bound && priority != nil && before == *priority) {
			continue
		}
		if err := writeAccountPoolRelationship(ctx, client, account.AccountID, edit.GroupID, bound, priority); err != nil {
			return nil, err
		}
		switch {
		case priority == nil:
			remaining--
		case !bound:
			remaining++
		}
		changed = append(changed, edit.GroupID)
	}
	if remaining == 0 {
		// Removing the final link puts the account in Relay's ungrouped
		// scheduling pool, outside the scope of a group representative.
		return nil, service.ErrAccountPoolScopeDenied
	}
	return changed, nil
}

func writeAccountPoolRelationship(ctx context.Context, client *dbent.Client, accountID, groupID int64, bound bool, priority *int) error {
	switch {
	case priority == nil:
		_, err := client.AccountGroup.Delete().Where(dbaccountgroup.AccountIDEQ(accountID), dbaccountgroup.GroupIDEQ(groupID)).Exec(ctx)
		return err
	case bound:
		_, err := client.AccountGroup.Update().Where(dbaccountgroup.AccountIDEQ(accountID), dbaccountgroup.GroupIDEQ(groupID)).SetPriority(*priority).Save(ctx)
		return err
	default:
		return client.AccountGroup.Create().SetAccountID(accountID).SetGroupID(groupID).SetPriority(*priority).Exec(ctx)
	}
}
