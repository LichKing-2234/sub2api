package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestEvaluateOpenAIFastPolicy_AccountScopedRuleOverridesUserAndGlobalRules(t *testing.T) {
	settings := &OpenAIFastPolicySettings{
		Rules: []OpenAIFastPolicyRule{
			{ServiceTier: OpenAIFastTierPriority, Action: BetaPolicyActionFilter, Scope: BetaPolicyScopeAll},
			{ServiceTier: OpenAIFastTierPriority, Action: BetaPolicyActionBlock, Scope: BetaPolicyScopeAll, UserIDs: []int64{42}, ErrorMessage: "user"},
			{ServiceTier: OpenAIFastTierPriority, Action: BetaPolicyActionPass, Scope: BetaPolicyScopeAll, AccountIDs: []int64{7}},
		},
	}
	svc := newOpenAIGatewayServiceWithSettings(t, settings)
	targetAccount := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	otherAccount := &Account{ID: 8, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	userCtx := context.WithValue(context.Background(), ctxkey.UserID, int64(42))

	action, _ := svc.evaluateOpenAIFastPolicy(userCtx, targetAccount, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionPass, action, "account rule wins over the user rule")

	action, msg := svc.evaluateOpenAIFastPolicy(userCtx, otherAccount, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionBlock, action, "user rule still applies to other accounts")
	require.Equal(t, "user", msg)

	action, _ = svc.evaluateOpenAIFastPolicy(context.Background(), otherAccount, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionFilter, action, "global rule applies when no specific rule matches")

	action, _ = svc.evaluateOpenAIFastPolicy(context.Background(), nil, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionFilter, action, "account rules never match an unknown account")
}

func TestEvaluateOpenAIFastPolicy_AccountAndUserRuleRequiresBoth(t *testing.T) {
	settings := &OpenAIFastPolicySettings{
		Rules: []OpenAIFastPolicyRule{
			{ServiceTier: OpenAIFastTierPriority, Action: BetaPolicyActionFilter, Scope: BetaPolicyScopeAll, AccountIDs: []int64{7}, UserIDs: []int64{42}},
		},
	}
	svc := newOpenAIGatewayServiceWithSettings(t, settings)
	account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	matchingCtx := context.WithValue(context.Background(), ctxkey.UserID, int64(42))
	action, _ := svc.evaluateOpenAIFastPolicy(matchingCtx, account, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionFilter, action)

	otherUserCtx := context.WithValue(context.Background(), ctxkey.UserID, int64(43))
	action, _ = svc.evaluateOpenAIFastPolicy(otherUserCtx, account, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionPass, action)

	action, _ = svc.evaluateOpenAIFastPolicy(matchingCtx, &Account{ID: 8, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, "gpt-5.5", OpenAIFastTierPriority)
	require.Equal(t, BetaPolicyActionPass, action)
}

func TestApplyOpenAIFastPolicyToBody_AccountScopedForcePriorityInjectsMissingTier(t *testing.T) {
	settings := &OpenAIFastPolicySettings{
		Rules: []OpenAIFastPolicyRule{{
			ServiceTier: OpenAIFastTierMissing,
			Action:      OpenAIFastPolicyActionForcePriority,
			Scope:       BetaPolicyScopeAll,
			AccountIDs:  []int64{7},
		}},
	}
	svc := newOpenAIGatewayServiceWithSettings(t, settings)
	body := []byte(`{"model":"gpt-5.5"}`)

	updated, err := svc.applyOpenAIFastPolicyToBody(context.Background(), &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, "gpt-5.5", body)
	require.NoError(t, err)
	require.Equal(t, OpenAIFastTierPriority, gjson.GetBytes(updated, "service_tier").String())

	updated, err = svc.applyOpenAIFastPolicyToBody(context.Background(), &Account{ID: 8, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, "gpt-5.5", body)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(updated, "service_tier").Exists())
}

func TestSetOpenAIFastPolicySettings_AccountIDsValidation(t *testing.T) {
	repo := &openAIFastPolicyRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})
	rule := func(accountIDs ...int64) *OpenAIFastPolicySettings {
		return &OpenAIFastPolicySettings{Rules: []OpenAIFastPolicyRule{{
			ServiceTier: OpenAIFastTierPriority,
			Action:      BetaPolicyActionPass,
			Scope:       BetaPolicyScopeAll,
			AccountIDs:  accountIDs,
		}}}
	}

	require.Error(t, svc.SetOpenAIFastPolicySettings(context.Background(), rule(0)))
	require.Error(t, svc.SetOpenAIFastPolicySettings(context.Background(), rule(-1)))
	require.Error(t, svc.SetOpenAIFastPolicySettings(context.Background(), rule(7, 7)))

	require.NoError(t, svc.SetOpenAIFastPolicySettings(context.Background(), rule(7, 8)))
	got, err := svc.GetOpenAIFastPolicySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, []int64{7, 8}, got.Rules[0].AccountIDs)
}
