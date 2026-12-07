package handler

import (
	"net/http"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Fork-only (LichKing-2234/sub2api): capture the client-declared Codex turn
// metadata for usage_turn_meta. Everything here returns nil when
// gateway.usage_turn_meta_enabled is off (GATEWAY_USAGE_TURN_META_ENABLED=false),
// leaving the request paths exactly as they were.

func usageTurnMetaEnabled(cfg *config.Config) bool {
	return cfg != nil && cfg.Gateway.UsageTurnMetaEnabled
}

// captureUsageTurnMeta reads the metadata of one HTTP request. Call it on the
// body as received, before the gateway rewrites identity fields for upstream.
func captureUsageTurnMeta(cfg *config.Config, header http.Header, body []byte) *service.CodexTurnMeta {
	if !usageTurnMetaEnabled(cfg) {
		return nil
	}
	return service.ExtractCodexTurnMeta(header, body)
}

// wsUsageTurnMeta keeps each WebSocket turn's metadata until its usage is
// recorded. Only per-turn payloads are read: the handshake header describes the
// first turn only. The first capture of a turn wins, so a retried or failed-over
// attempt keeps the metadata the client sent; take removes it once used.
type wsUsageTurnMeta struct {
	enabled bool
	mu      sync.Mutex
	byTurn  map[int]*service.CodexTurnMeta
}

func newWSUsageTurnMeta(cfg *config.Config) *wsUsageTurnMeta {
	return &wsUsageTurnMeta{enabled: usageTurnMetaEnabled(cfg)}
}

func (w *wsUsageTurnMeta) capture(turn int, payload []byte) {
	if w == nil || !w.enabled {
		return
	}
	meta := service.ExtractCodexTurnMeta(nil, payload)
	if meta == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.byTurn == nil {
		w.byTurn = make(map[int]*service.CodexTurnMeta)
	}
	if _, exists := w.byTurn[turn]; !exists {
		w.byTurn[turn] = meta
	}
}

func (w *wsUsageTurnMeta) take(turn int) *service.CodexTurnMeta {
	if w == nil || !w.enabled {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	meta := w.byTurn[turn]
	delete(w.byTurn, turn)
	return meta
}
