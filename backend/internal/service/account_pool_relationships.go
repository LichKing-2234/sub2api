package service

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrAccountPoolAuthorityMismatch   = infraerrors.Conflict("ACCOUNT_POOL_AUTHORITY_MISMATCH", "Relay 逻辑数据源不一致")
	ErrAccountPoolReceiptUnknown      = infraerrors.NotFound("ACCOUNT_POOL_RECEIPT_UNKNOWN", "没有可核实的操作回执")
	ErrAccountPoolScopeDenied         = infraerrors.Forbidden("ACCOUNT_POOL_SCOPE_DENIED", "管理密钥未获本批次的账户池权限")
	ErrAccountPoolActiveSubscriptions = infraerrors.Conflict("ACCOUNT_POOL_ACTIVE_SUBSCRIPTIONS", "分组仍有活跃订阅，无法清空账号池")
	ErrAccountPoolStale               = infraerrors.Conflict("ACCOUNT_POOL_STALE", "已审阅的账户池关系已变化，请刷新后重试")
	ErrAccountPoolConflict            = infraerrors.Conflict("ACCOUNT_POOL_OPERATION_CONFLICT", "操作标识已用于另一批次")
	ErrAccountPoolInvalid             = infraerrors.New(http.StatusUnprocessableEntity, "ACCOUNT_POOL_INVALID", "账户池批次或关系无效")
	ErrAccountPoolNotCommitted        = infraerrors.ServiceUnavailable("ACCOUNT_POOL_NOT_COMMITTED", "账户池操作已终止且未提交")
	ErrAccountPoolUnavailable         = infraerrors.ServiceUnavailable("ACCOUNT_POOL_UNAVAILABLE", "账户池提交暂不可用")
)

type AccountPoolBatch struct {
	AuthorityID        string               `json:"authority_id,omitempty"`
	OperationKey       string               `json:"operation_key"`
	Platform           string               `json:"platform"`
	Accounts           []AccountPoolAccount `json:"accounts"`
	ExpectedPoolCounts []AccountPoolCount   `json:"expected_pool_counts,omitempty"`
	DurableReceipt     bool                 `json:"durable_receipt,omitempty"`
	RequestSHA256      string               `json:"-"`
}

type AccountPoolCount struct {
	GroupID      int64  `json:"group_id"`
	AccountCount *int64 `json:"account_count"`
}

type AccountPoolAccount struct {
	AccountID       int64                     `json:"account_id"`
	RequiredGroupID int64                     `json:"required_group_id"`
	Expected        []AccountPoolRelationship `json:"expected"`
	Edits           []AccountPoolRelationship `json:"edits"`
}

type AccountPoolRelationship struct {
	GroupID  int64           `json:"group_id"`
	Priority json.RawMessage `json:"priority"`
}

// ScopedAccountPool is separate from the generic account update surface.
type ScopedAccountPool interface {
	CommitAccountPoolRelationships(context.Context, AccountPoolBatch) error
}

func (s *adminServiceImpl) CommitAccountPoolRelationships(ctx context.Context, batch AccountPoolBatch) error {
	principal := adminaccess.RestrictedFromContext(ctx)
	if principal == nil || len(principal.Policy.RulesFor(adminaccess.AccountPoolWrite)) == 0 {
		return ErrAccountPoolScopeDenied
	}
	repo, ok := s.accountRepo.(ScopedAccountPool)
	if !ok {
		return ErrAccountPoolUnavailable
	}
	return repo.CommitAccountPoolRelationships(ctx, batch)
}

// Normalize validates the input and gives equivalent requests the same ordering
// for comparisons and idempotency. An absent expected relation means unbound.
func (batch *AccountPoolBatch) Normalize() error {
	if batch.DurableReceipt && (batch.AuthorityID == "" || !validLowerHex(batch.RequestSHA256, 64)) {
		return ErrAccountPoolInvalid
	}
	if batch.AuthorityID != "" && (!ValidRelayAuthorityID(batch.AuthorityID) || !ValidAccountPoolReceiptKey(batch.OperationKey)) {
		return ErrAccountPoolInvalid
	}
	if len(batch.OperationKey) == 0 || len(batch.OperationKey) > 128 ||
		strings.ContainsFunc(batch.OperationKey, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) }) ||
		!domain.IsConcretePlatform(batch.Platform) ||
		len(batch.Accounts) == 0 || len(batch.Accounts) > 100 {
		return ErrAccountPoolInvalid
	}
	batch.Accounts = slices.Clone(batch.Accounts)
	slices.SortFunc(batch.Accounts, func(a, b AccountPoolAccount) int { return cmp.Compare(a.AccountID, b.AccountID) })
	total := 0
	var removalGroups map[int64]struct{}
	if len(batch.ExpectedPoolCounts) > 0 {
		removalGroups = make(map[int64]struct{})
	}
	for i := range batch.Accounts {
		account := &batch.Accounts[i]
		total += len(account.Edits)
		if total > 500 || account.AccountID <= 0 || account.RequiredGroupID <= 0 ||
			(i > 0 && account.AccountID == batch.Accounts[i-1].AccountID) ||
			account.Expected == nil || len(account.Edits) == 0 || len(account.Expected) > len(account.Edits) {
			return ErrAccountPoolInvalid
		}
		account.Edits = slices.Clone(account.Edits)
		editGroups := make(map[int64]bool, len(account.Edits))
		for j := range account.Edits {
			edit := &account.Edits[j]
			if _, duplicate := editGroups[edit.GroupID]; duplicate || !edit.normalizePriority(true) {
				return ErrAccountPoolInvalid
			}
			editGroups[edit.GroupID] = string(edit.Priority) == "null"
		}
		account.Expected = slices.Clone(account.Expected)
		for j := range account.Expected {
			expected := &account.Expected[j]
			remove, ok := editGroups[expected.GroupID]
			if !ok || !expected.normalizePriority(false) {
				return ErrAccountPoolInvalid
			}
			if remove && removalGroups != nil {
				removalGroups[expected.GroupID] = struct{}{}
			}
			delete(editGroups, expected.GroupID)
		}
		slices.SortFunc(account.Edits, comparePoolGroups)
		slices.SortFunc(account.Expected, comparePoolGroups)
	}
	if len(batch.ExpectedPoolCounts) != len(removalGroups) {
		return ErrAccountPoolInvalid
	}
	batch.ExpectedPoolCounts = slices.Clone(batch.ExpectedPoolCounts)
	slices.SortFunc(batch.ExpectedPoolCounts, func(a, b AccountPoolCount) int { return cmp.Compare(a.GroupID, b.GroupID) })
	for _, count := range batch.ExpectedPoolCounts {
		if _, ok := removalGroups[count.GroupID]; !ok || count.AccountCount == nil || *count.AccountCount < 1 {
			return ErrAccountPoolInvalid
		}
		delete(removalGroups, count.GroupID)
	}
	return nil
}

func (r *AccountPoolRelationship) normalizePriority(allowNull bool) bool {
	if r.GroupID <= 0 || len(r.Priority) == 0 {
		return false
	}
	var priority *int32
	if json.Unmarshal(r.Priority, &priority) != nil || (priority == nil && !allowNull) {
		return false
	}
	r.Priority, _ = json.Marshal(priority)
	return true
}

func comparePoolGroups(a, b AccountPoolRelationship) int { return cmp.Compare(a.GroupID, b.GroupID) }
