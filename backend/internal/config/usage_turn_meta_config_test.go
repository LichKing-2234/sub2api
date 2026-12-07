package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Fork-only: usage_turn_meta collection is on by default (merging the change is
// the decision to collect) and can be turned off with one environment variable.
func TestLoadUsageTurnMetaEnabledByDefault(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	require.True(t, cfg.Gateway.UsageTurnMetaEnabled)
}

func TestLoadUsageTurnMetaDisabledFromEnv(t *testing.T) {
	resetViperWithJWTSecret(t)
	t.Setenv("GATEWAY_USAGE_TURN_META_ENABLED", "false")
	cfg, err := Load()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.UsageTurnMetaEnabled)
}

// A Config built by hand (tests, tools) is not loaded through viper, so its zero
// value stays off and nothing is collected outside a real server process.
func TestZeroValueConfigKeepsUsageTurnMetaOff(t *testing.T) {
	require.False(t, (&Config{}).Gateway.UsageTurnMetaEnabled)
}
