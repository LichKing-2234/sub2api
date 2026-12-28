package repository

import (
	"context"
	"database/sql"
	"errors"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *accountRepository) LookupAccountPoolEvidence(ctx context.Context, evidence service.AccountPoolEvidence) (service.AccountPoolEvidence, error) {
	if adminaccess.RestrictedFromContext(ctx) != nil {
		return service.AccountPoolEvidence{}, service.ErrAccountPoolScopeDenied
	}
	if !evidence.Valid() {
		return service.AccountPoolEvidence{}, service.ErrAccountPoolInvalid
	}
	var found *service.AccountPoolEvidence
	var lookupErr error
	err := r.WithAccountPoolAuthorityRead(ctx, evidence.AuthorityID, func(ctx context.Context, _ string) {
		found, lookupErr = findAccountPoolEvidence(ctx, clientFromContext(ctx, r.client), evidence.RelayKeyID, evidence.OperationKey)
	})
	if err != nil {
		return service.AccountPoolEvidence{}, err
	}
	if lookupErr != nil {
		return service.AccountPoolEvidence{}, lookupErr
	}
	if !matchesAccountPoolEvidence(found, evidence) {
		return service.AccountPoolEvidence{}, service.ErrAccountPoolReceiptUnknown
	}
	return *found, nil
}

func findAccountPoolEvidence(ctx context.Context, client *dbent.Client, keyID, operationKey string) (*service.AccountPoolEvidence, error) {
	found := service.AccountPoolEvidence{RelayKeyID: keyID, OperationKey: operationKey}
	err := scanSingleRow(ctx, client, `
		SELECT authority_id::text, request_sha256, status
		FROM account_pool_operation_outcomes
		WHERE relay_key_id = $1 AND operation_key_hash = $2`,
		[]any{keyID, service.HashIdempotencyKey(operationKey)}, &found.AuthorityID, &found.RequestSHA256, &found.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &found, nil
}

func matchesAccountPoolEvidence(found *service.AccountPoolEvidence, requested service.AccountPoolEvidence) bool {
	return found != nil && found.AuthorityID == requested.AuthorityID && found.RequestSHA256 == requested.RequestSHA256
}

func recordAccountPoolEvidence(ctx context.Context, client *dbent.Client, evidence service.AccountPoolEvidence) error {
	_, err := client.ExecContext(ctx, `
		INSERT INTO account_pool_operation_outcomes
			(relay_key_id, operation_key_hash, authority_id, request_sha256, status)
		VALUES ($1, $2, $3, $4, $5)`,
		evidence.RelayKeyID, service.HashIdempotencyKey(evidence.OperationKey), evidence.AuthorityID, evidence.RequestSHA256, evidence.Status)
	return err
}

// accountPoolDefinitiveError is restricted to business denials or PostgreSQL
// lock errors before any COMMIT. Its caller must still prove rollback and
// persist the terminal evidence before reporting an outcome.
func accountPoolDefinitiveError(err error) *infraerrors.ApplicationError {
	switch {
	case errors.Is(err, service.ErrAccountPoolScopeDenied),
		errors.Is(err, service.ErrAccountPoolActiveSubscriptions),
		errors.Is(err, service.ErrAccountPoolStale),
		errors.Is(err, service.ErrAccountPoolInvalid):
		return infraerrors.FromError(err)
	}
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		switch pgErr.SQLState() {
		case "55P03", "40P01": // lock unavailable or deadlock
			return service.ErrAccountPoolNotCommitted
		}
	}
	return nil
}
