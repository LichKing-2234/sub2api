package service

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
)

const (
	AccountPoolOutcomeCommitted    = "committed"
	AccountPoolOutcomeNotCommitted = "not_committed"
)

// AccountPoolEvidence identifies one exact source-bound wire request.
type AccountPoolEvidence struct {
	AuthorityID   string `json:"authority_id"`
	OperationKey  string `json:"operation_key"`
	RelayKeyID    string `json:"relay_key_id"`
	RequestSHA256 string `json:"request_sha256"`
	Status        string `json:"status"`
}

func (e AccountPoolEvidence) Valid() bool {
	return ValidRelayAuthorityID(e.AuthorityID) && ValidAccountPoolReceiptKey(e.OperationKey) &&
		validLowerHex(e.RelayKeyID, 24) && validLowerHex(e.RequestSHA256, 64)
}

func (e AccountPoolEvidence) Metadata() map[string]string {
	return map[string]string{
		"authority_id": e.AuthorityID, "operation_key": e.OperationKey,
		"relay_key_id": e.RelayKeyID, "request_sha256": e.RequestSHA256, "status": e.Status,
	}
}

func validLowerHex(value string, size int) bool {
	const digits = "0123456789abcdef"
	return len(value) == size && strings.IndexFunc(value, func(r rune) bool { return !strings.ContainsRune(digits, r) }) < 0
}

type AccountPoolRecoveryReader interface {
	LookupAccountPoolEvidence(context.Context, AccountPoolEvidence) (AccountPoolEvidence, error)
}

func (s *adminServiceImpl) LookupAccountPoolEvidence(ctx context.Context, evidence AccountPoolEvidence) (AccountPoolEvidence, error) {
	if adminaccess.RestrictedFromContext(ctx) != nil {
		return AccountPoolEvidence{}, ErrAccountPoolScopeDenied
	}
	repo, ok := s.accountRepo.(AccountPoolRecoveryReader)
	if !ok {
		return AccountPoolEvidence{}, ErrAccountPoolUnavailable
	}
	return repo.LookupAccountPoolEvidence(ctx, evidence)
}
