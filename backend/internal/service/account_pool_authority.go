package service

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// AccountPoolAuthority binds observations and receipts to the same Relay database.
type AccountPoolAuthority interface {
	AccountPoolAuthorityID(context.Context) (string, error)
	WithAccountPoolAuthorityRead(context.Context, string, func(context.Context, string)) error
	LookupAccountPoolReceipt(context.Context, string, string) error
}

func ValidRelayAuthorityID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

// Receipt keys travel as a single URL path segment.
func ValidAccountPoolReceiptKey(key string) bool {
	const pathCharacters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.~"
	return len(key) > 0 && len(key) <= 128 && key != "." && key != ".." &&
		strings.IndexFunc(key, func(r rune) bool { return !strings.ContainsRune(pathCharacters, r) }) < 0
}

func (s *adminServiceImpl) AccountPoolAuthorityID(ctx context.Context) (string, error) {
	repo, ok := s.accountRepo.(AccountPoolAuthority)
	if !ok {
		return "", ErrAccountPoolUnavailable
	}
	return repo.AccountPoolAuthorityID(ctx)
}

func (s *adminServiceImpl) WithAccountPoolAuthorityRead(ctx context.Context, expected string, run func(context.Context, string)) error {
	repo, ok := s.accountRepo.(AccountPoolAuthority)
	if !ok {
		return ErrAccountPoolUnavailable
	}
	return repo.WithAccountPoolAuthorityRead(ctx, expected, run)
}

func (s *adminServiceImpl) LookupAccountPoolReceipt(ctx context.Context, expected, operationKey string) error {
	repo, ok := s.accountRepo.(AccountPoolAuthority)
	if !ok {
		return ErrAccountPoolUnavailable
	}
	return repo.LookupAccountPoolReceipt(ctx, expected, operationKey)
}
