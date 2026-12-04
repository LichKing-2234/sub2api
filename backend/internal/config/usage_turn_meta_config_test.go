package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Fork-only: usage_turn_meta collection must stay off unless explicitly enabled.
func TestLoadUsageTurnMetaDisabledByDefault(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.UsageTurnMetaEnabled)
}

func TestLoadUsageTurnMetaEnabledFromEnv(t *testing.T) {
	resetViperWithJWTSecret(t)
	t.Setenv("GATEWAY_USAGE_TURN_META_ENABLED", "true")
	cfg, err := Load()
	require.NoError(t, err)
	require.True(t, cfg.Gateway.UsageTurnMetaEnabled)
}
