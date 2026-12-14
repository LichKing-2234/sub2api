package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func oauthAccountWithResetCredits(id int64, available int, expiresAt ...string) *Account {
	credits := make([]any, 0, len(expiresAt))
	for _, value := range expiresAt {
		credits = append(credits, map[string]any{"expires_at": value})
	}
	return &Account{
		ID:       id,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			openaiQuotaResetCreditsKey: map[string]any{"available_count": float64(available), "credits": credits},
		},
	}
}

func TestOpenAIAccountResetCreditCount(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	future := now.Add(48 * time.Hour).Format(time.RFC3339)
	past := now.Add(-time.Hour).Format(time.RFC3339)

	count, ok := openAIAccountResetCreditCount(oauthAccountWithResetCredits(1, 4, future, future, future, future), now)
	require.True(t, ok)
	require.Equal(t, 4, count)

	count, ok = openAIAccountResetCreditCount(oauthAccountWithResetCredits(1, 4, future, past, future, past), now)
	require.True(t, ok)
	require.Equal(t, 2, count, "expired credits are not counted")

	count, ok = openAIAccountResetCreditCount(oauthAccountWithResetCredits(1, 1, "not-a-time"), now)
	require.True(t, ok)
	require.Equal(t, 1, count, "unparseable expirations are kept, as the account list keeps them")

	count, ok = openAIAccountResetCreditCount(oauthAccountWithResetCredits(1, 0), now)
	require.True(t, ok)
	require.Equal(t, 0, count)

	_, ok = openAIAccountResetCreditCount(&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}, now)
	require.False(t, ok, "accounts never queried have no count")
	_, ok = openAIAccountResetCreditCount(nil, now)
	require.False(t, ok)
}

func TestEvaluateOpenAIFastPolicy_MinResetCreditsRuleOverridesUserAndGlobalRules(t *testing.T) {
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	settings := &OpenAIFastPolicySettings{
		Rules: []OpenAIFastPolicyRule{
			{ServiceTier: OpenAIFastTierAny, Action: BetaPolicyActionFilter, Scope: BetaPolicyScopeAll},
			{ServiceTier: OpenAIFastTierAny, Action: BetaPolicyActionBlock, Scope: BetaPolicyScopeAll, UserIDs: []int64{42}, ErrorMessage: "user"},
			{ServiceTier: OpenAIFastTierAny, Action: OpenAIFastPolicyActionForcePriority, Scope: BetaPolicyScopeOAuth, MinResetCredits: 4},
		},
	}
	svc := newOpenAIGatewayServiceWithSettings(t, settings)
	fourCards := oauthAccountWithResetCredits(1, 4, future, future, future, future)
	threeCards := oauthAccountWithResetCredits(2, 3, future, future, future)
	unknown := &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	userCtx := context.WithValue(context.Background(), ctxkey.UserID, int64(42))

	action, _ := svc.evaluateOpenAIFastPolicy(userCtx, fourCards, "gpt-5.5", OpenAIFastTierFlex)
	require.Equal(t, OpenAIFastPolicyActionForcePriority, action, "reset-credit rule wins over user and global rules")

	action, msg := svc.evaluateOpenAIFastPolicy(userCtx, threeCards, "gpt-5.5", OpenAIFastTierFlex)
	require.Equal(t, BetaPolicyActionBlock, action, "below the threshold the user rule applies")
	require.Equal(t, "user", msg)

	action, _ = svc.evaluateOpenAIFastPolicy(context.Background(), threeCards, "gpt-5.5", OpenAIFastTierFlex)
	require.Equal(t, BetaPolicyActionFilter, action)

	action, _ = svc.evaluateOpenAIFastPolicy(context.Background(), unknown, "gpt-5.5", OpenAIFastTierFlex)
	require.Equal(t, BetaPolicyActionFilter, action, "unknown counts never match a threshold")

	action, _ = svc.evaluateOpenAIFastPolicy(context.Background(), nil, "gpt-5.5", OpenAIFastTierFlex)
	require.Equal(t, BetaPolicyActionFilter, action)
}

func TestEvaluateOpenAIFastPolicy_MinResetCreditsAndUserRuleRequiresBoth(t *testing.T) {
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	settings := &OpenAIFastPolicySettings{
		Rules: []OpenAIFastPolicyRule{
			{ServiceTier: OpenAIFastTierPriority, Action: BetaPolicyActionFilter, Scope: BetaPolicyScopeAll, MinResetCredits: 2, UserIDs: []int64{42}},
		},
	}
	svc := newOpenAIGatewayServiceWithSettings(t, settings)
	account := oauthAccountWithResetCredits(1, 2, future, future)

	matching := context.WithValue(context.Background(), ctxkey.UserID, int64(42))
	action, _ := svc.evaluateOpenAIFastPolicy(matching, account, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionFilter, action)

	other := context.WithValue(context.Background(), ctxkey.UserID, int64(43))
	action, _ = svc.evaluateOpenAIFastPolicy(other, account, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionPass, action)

	action, _ = svc.evaluateOpenAIFastPolicy(matching, oauthAccountWithResetCredits(2, 1, future), "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionPass, action)
}

func TestApplyOpenAIFastPolicyToBody_MinResetCreditsForcesMissingTier(t *testing.T) {
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	settings := &OpenAIFastPolicySettings{
		Rules: []OpenAIFastPolicyRule{{
			ServiceTier:     OpenAIFastTierMissing,
			Action:          OpenAIFastPolicyActionForcePriority,
			Scope:           BetaPolicyScopeOAuth,
			MinResetCredits: 4,
		}},
	}
	svc := newOpenAIGatewayServiceWithSettings(t, settings)
	body := []byte(`{"model":"gpt-5.5"}`)

	updated, err := svc.applyOpenAIFastPolicyToBody(context.Background(), oauthAccountWithResetCredits(1, 4, future, future, future, future), "gpt-5.5", body)
	require.NoError(t, err)
	require.Equal(t, OpenAIFastTierPriority, gjson.GetBytes(updated, "service_tier").String())

	// One of the four cards expired, so the account dropped below the threshold.
	updated, err = svc.applyOpenAIFastPolicyToBody(context.Background(), oauthAccountWithResetCredits(1, 4, future, future, future, past), "gpt-5.5", body)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(updated, "service_tier").Exists())
}

func TestSetOpenAIFastPolicySettings_MinResetCreditsValidation(t *testing.T) {
	repo := &openAIFastPolicyRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})
	rule := func(minResetCredits int) *OpenAIFastPolicySettings {
		return &OpenAIFastPolicySettings{Rules: []OpenAIFastPolicyRule{{
			ServiceTier:     OpenAIFastTierPriority,
			Action:          BetaPolicyActionPass,
			Scope:           BetaPolicyScopeAll,
			MinResetCredits: minResetCredits,
		}}}
	}

	require.Error(t, svc.SetOpenAIFastPolicySettings(context.Background(), rule(-1)))
	require.NoError(t, svc.SetOpenAIFastPolicySettings(context.Background(), rule(4)))
	got, err := svc.GetOpenAIFastPolicySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, 4, got.Rules[0].MinResetCredits)
}
