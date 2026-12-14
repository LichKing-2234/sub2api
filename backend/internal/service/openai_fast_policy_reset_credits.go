package service

import (
	"encoding/json"
	"math"
	"strings"
	"time"
)

// OpenAI fast policy 规则分层，数值越大越优先。
const (
	openAIFastPolicyLayerGlobal = iota
	openAIFastPolicyLayerUser
	openAIFastPolicyLayerResetCredits
)

func openAIFastPolicyRuleLayer(rule OpenAIFastPolicyRule) int {
	switch {
	case rule.MinResetCredits > 0:
		return openAIFastPolicyLayerResetCredits
	case len(rule.UserIDs) > 0:
		return openAIFastPolicyLayerUser
	default:
		return openAIFastPolicyLayerGlobal
	}
}

// openAIFastPolicyResetCreditsMatch reports whether an account with the given
// cached reset-credit count satisfies a rule's MinResetCredits. A rule without
// a threshold matches every account; a threshold never matches an account whose
// count is unknown.
func openAIFastPolicyResetCreditsMatch(minResetCredits, resetCredits int, known bool) bool {
	if minResetCredits <= 0 {
		return true
	}
	return known && resetCredits >= minResetCredits
}

// openAIFastPolicyAccountResetCredits reads the account's reset-credit count
// only when some rule needs it, so requests under rule sets without thresholds
// skip the extra parsing.
func openAIFastPolicyAccountResetCredits(settings *OpenAIFastPolicySettings, account *Account) (int, bool) {
	if settings == nil || account == nil {
		return 0, false
	}
	for _, rule := range settings.Rules {
		if rule.MinResetCredits > 0 {
			return openAIAccountResetCreditCount(account, time.Now())
		}
	}
	return 0, false
}

// openAIAccountResetCreditCount returns the unexpired reset credits cached in
// codex_reset_credit_snapshot: available_count clamped to [0, listed credits
// that have not expired]. It matches the count the admin account list shows
// next to "次数" and the list's reset-credit filter. Credits whose expires_at is
// not an RFC 3339 timestamp are kept, as the list keeps them. The second result
// is false when the snapshot has no numeric available_count.
func openAIAccountResetCreditCount(account *Account, now time.Time) (int, bool) {
	if account == nil || len(account.Extra) == 0 {
		return 0, false
	}
	snapshot, ok := account.Extra[openaiQuotaResetCreditsKey].(map[string]any)
	if !ok {
		return 0, false
	}
	available, ok := resetCreditSnapshotNumber(snapshot["available_count"])
	if !ok {
		return 0, false
	}
	listed := 0
	credits, _ := snapshot["credits"].([]any)
	for _, raw := range credits {
		credit, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		expiresAt, ok := credit["expires_at"].(string)
		if !ok || strings.TrimSpace(expiresAt) == "" {
			continue
		}
		if expiry, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(expiresAt)); err == nil && !expiry.After(now) {
			continue
		}
		listed++
	}
	count := int(math.Max(available, 0))
	if listed < count {
		count = listed
	}
	return count, true
}

func resetCreditSnapshotNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		parsed, err := v.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}
