package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type accountPoolReceiptBinding struct {
	AuthorityID  string    `json:"authority_id"`
	KeyUpdatedAt time.Time `json:"key_updated_at"`
}

func (r *accountRepository) AccountPoolAuthorityID(ctx context.Context) (string, error) {
	return fetchAccountPoolAuthorityID(ctx, r.client, "", false)
}

func (r *accountRepository) WithAccountPoolAuthorityRead(ctx context.Context, expected string, run func(context.Context, string)) error {
	if !service.ValidRelayAuthorityID(expected) {
		return service.ErrAccountPoolInvalid
	}
	tx, err := r.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ctx = dbent.NewTxContext(ctx, tx)
	id, err := fetchAccountPoolAuthorityID(ctx, tx.Client(), expected, false)
	if err != nil {
		return err
	}
	run(ctx, id)
	return nil
}

func fetchAccountPoolAuthorityID(ctx context.Context, exec sqlExecutor, expected string, lock bool) (string, error) {
	query := "SELECT value FROM settings WHERE key = 'relay_authority_id'"
	if lock {
		query += " FOR SHARE"
	}
	var id string
	if err := scanSingleRow(ctx, exec, query, nil, &id); err != nil {
		return "", err
	}
	if !service.ValidRelayAuthorityID(id) {
		return "", service.ErrAccountPoolUnavailable
	}
	if expected != "" && expected != id {
		return "", service.ErrAccountPoolAuthorityMismatch
	}
	return id, nil
}

func (r *accountRepository) LookupAccountPoolReceipt(ctx context.Context, expected, operationKey string) error {
	principal := restrictedAccountPoolPrincipal(ctx)
	if principal == nil {
		return service.ErrAccountPoolScopeDenied
	}
	if !service.ValidAccountPoolReceiptKey(operationKey) {
		return service.ErrAccountPoolInvalid
	}

	var receiptErr error
	if err := r.WithAccountPoolAuthorityRead(ctx, expected, func(ctx context.Context, authorityID string) {
		client := clientFromContext(ctx, r.client)
		receiptErr = lookupBoundAccountPoolReceipt(ctx, client, principal, authorityID, operationKey)
	}); err != nil {
		return err
	}
	return receiptErr
}

func lookupBoundAccountPoolReceipt(ctx context.Context, client *dbent.Client, principal *adminaccess.Principal, authorityID, operationKey string) error {
	if err := verifyAccountPoolCredential(ctx, client, principal, false); err != nil {
		return err
	}
	store := &idempotencyRepository{sql: client}
	record, err := store.GetByScopeAndKeyHash(ctx, accountPoolReceiptScope(principal.KeyID), service.HashIdempotencyKey(operationKey))
	if err != nil {
		return err
	}
	if record == nil || record.Status != service.IdempotencyStatusSucceeded || record.ResponseBody == nil ||
		!record.ExpiresAt.After(time.Now()) {
		return service.ErrAccountPoolReceiptUnknown
	}

	var binding accountPoolReceiptBinding
	if json.Unmarshal([]byte(*record.ResponseBody), &binding) != nil ||
		binding.AuthorityID != authorityID || !binding.KeyUpdatedAt.Equal(principal.KeyUpdatedAt) {
		return service.ErrAccountPoolReceiptUnknown
	}
	return nil
}

func accountPoolReceiptScope(keyID string) string { return "admin.account_pool:" + keyID }

func restrictedAccountPoolPrincipal(ctx context.Context) *adminaccess.Principal {
	principal := adminaccess.RestrictedFromContext(ctx)
	if principal == nil || principal.KeyID == "" || principal.KeyUpdatedAt.IsZero() ||
		len(principal.Policy.RulesFor(adminaccess.AccountPoolWrite)) == 0 {
		return nil
	}
	return principal
}

func verifyAccountPoolCredential(ctx context.Context, client *dbent.Client, principal *adminaccess.Principal, lock bool) error {
	// Writes retain this lock through commit. A receipt lookup validates the
	// same version within its read-only snapshot.
	query := `
		SELECT k.id FROM scoped_admin_api_keys k JOIN users u ON u.id = k.created_by
		WHERE k.id = $1 AND k.updated_at = $2 AND k.enabled
		  AND k.revoked_at IS NULL AND k.deleted_at IS NULL
		  AND (k.expires_at IS NULL OR k.expires_at > clock_timestamp())
		  AND u.id = $3 AND u.status = 'active' AND u.role = 'admin' AND u.deleted_at IS NULL`
	if lock {
		query += " FOR SHARE OF k, u"
	}
	var keyID string
	err := scanSingleRow(ctx, client, query,
		[]any{principal.KeyID, principal.KeyUpdatedAt, principal.CreatorID}, &keyID)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrAccountPoolScopeDenied
	}
	return err
}
