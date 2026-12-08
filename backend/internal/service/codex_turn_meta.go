package service

import (
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
)

// Fork-only (LichKing-2234/sub2api): Codex turn metadata.
//
// Codex declares on every request which turn it belongs to and how that turn was
// started (x-codex-turn-metadata: turn_id / thread_source / turn_trigger /
// request_kind, plus thread_id / parent_thread_id / subagent_kind for sub-agents).
// The request archive stores these parsed fields next to each archived request so
// offline analysis can tell requests a person started from the ones the agent sent
// on its own, without re-parsing every body.
//
// The values are declared by the client. They are analysis input only and must not
// drive billing, routing or access decisions.

const (
	maxCodexTurnMetadataRawBytes = 8192
	maxCodexTurnTokenLength      = 64
)

// CodexTurnMeta holds the turn fields read from one Codex request.
type CodexTurnMeta struct {
	TurnID       string `json:"turn_id"`
	SessionID    string `json:"session_id,omitempty"`
	ThreadSource string `json:"thread_source,omitempty"`
	TurnTrigger  string `json:"turn_trigger,omitempty"`
	RequestKind  string `json:"request_kind,omitempty"`
	// ThreadID, ParentThreadID and SubagentKind are written by Codex itself when it
	// spawns sub-agents: a sub-agent has its own thread_id but shares the parent's
	// session_id, and carries parent_thread_id plus subagent_kind (e.g. thread_spawn).
	ThreadID       string `json:"thread_id,omitempty"`
	ParentThreadID string `json:"parent_thread_id,omitempty"`
	SubagentKind   string `json:"subagent_kind,omitempty"`
}

// ExtractCodexTurnMeta reads the Codex turn metadata of one request. The request
// body (client_metadata["x-codex-turn-metadata"]) wins because it is per request
// on both HTTP and WebSocket; the header is a fallback for HTTP clients that only
// send the header. It returns nil when there is no usable turn_id.
//
// Call it on the body exactly as the client sent it: the gateway later rewrites
// the identity fields inside this metadata for account isolation.
func ExtractCodexTurnMeta(header http.Header, body []byte) *CodexTurnMeta {
	if len(body) > 0 {
		raw := gjson.GetBytes(body, "client_metadata."+openAIWSTurnMetadataHeader).String()
		if meta := parseCodexTurnMetaRaw(raw); meta != nil {
			return meta
		}
	}
	if header == nil {
		return nil
	}
	return parseCodexTurnMetaRaw(header.Get(openAIWSTurnMetadataHeader))
}

func parseCodexTurnMetaRaw(raw string) *CodexTurnMeta {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxCodexTurnMetadataRawBytes || !gjson.Valid(raw) {
		return nil
	}
	doc := gjson.Parse(raw)
	if !doc.IsObject() {
		return nil
	}
	turnID := sanitizeCodexTurnToken(doc.Get("turn_id").String())
	if turnID == "" {
		return nil
	}
	return &CodexTurnMeta{
		TurnID:         turnID,
		SessionID:      sanitizeSessionID(doc.Get("session_id").String()),
		ThreadSource:   sanitizeCodexTurnToken(doc.Get("thread_source").String()),
		TurnTrigger:    sanitizeCodexTurnToken(doc.Get("turn_trigger").String()),
		RequestKind:    sanitizeCodexTurnToken(doc.Get("request_kind").String()),
		ThreadID:       sanitizeCodexTurnToken(doc.Get("thread_id").String()),
		ParentThreadID: sanitizeCodexTurnToken(doc.Get("parent_thread_id").String()),
		SubagentKind:   sanitizeCodexTurnToken(doc.Get("subagent_kind").String()),
	}
}

// sanitizeCodexTurnToken keeps a client-declared value only when it is a short
// ASCII token of letters, digits and "-_.:" (enough for UUIDs and the observed
// values such as composer, automation_heartbeat_scheduled or subagent). Anything
// else is dropped rather than truncated, so distinct values never alias.
func sanitizeCodexTurnToken(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || len(v) > maxCodexTurnTokenLength {
		return ""
	}
	for i := 0; i < len(v); i++ {
		ch := v[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
		case ch == '-', ch == '_', ch == '.', ch == ':':
		default:
			return ""
		}
	}
	return v
}
