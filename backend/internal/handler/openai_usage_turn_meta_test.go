package handler

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func turnMetaBody(turnID string) []byte {
	return []byte(`{"model":"m","client_metadata":{"x-codex-turn-metadata":"{\"turn_id\":\"` + turnID + `\",\"turn_trigger\":\"composer\"}"}}`)
}

func usageTurnMetaConfig(enabled bool) *config.Config {
	cfg := &config.Config{}
	cfg.Gateway.UsageTurnMetaEnabled = enabled
	return cfg
}

func TestCaptureUsageTurnMetaIsOffByDefault(t *testing.T) {
	header := http.Header{}
	header.Set("x-codex-turn-metadata", `{"turn_id":"h"}`)

	require.Nil(t, captureUsageTurnMeta(nil, header, turnMetaBody("t")))
	require.Nil(t, captureUsageTurnMeta(usageTurnMetaConfig(false), header, turnMetaBody("t")))

	meta := captureUsageTurnMeta(usageTurnMetaConfig(true), header, turnMetaBody("t"))
	require.NotNil(t, meta)
	require.Equal(t, "t", meta.TurnID)
	require.Equal(t, "composer", meta.TurnTrigger)
}

func TestWSUsageTurnMetaFirstCaptureWinsAndTakeClears(t *testing.T) {
	w := newWSUsageTurnMeta(usageTurnMetaConfig(true))
	w.capture(1, turnMetaBody("first"))
	w.capture(1, turnMetaBody("retry"))   // a retried attempt keeps the client's original
	w.capture(2, []byte(`{"model":"m"}`)) // no metadata: nothing stored

	require.Equal(t, "first", w.take(1).TurnID)
	require.Nil(t, w.take(1), "take must clear the turn")
	require.Nil(t, w.take(2))
}

func TestWSUsageTurnMetaDisabledIsNoop(t *testing.T) {
	w := newWSUsageTurnMeta(usageTurnMetaConfig(false))
	w.capture(1, turnMetaBody("t"))
	require.Nil(t, w.take(1))
	require.Nil(t, w.byTurn)

	var nilTracker *wsUsageTurnMeta
	require.NotPanics(t, func() {
		nilTracker.capture(1, turnMetaBody("t"))
		require.Nil(t, nilTracker.take(1))
	})
}
