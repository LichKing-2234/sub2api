package service

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/tidwall/gjson"
)

// Fork-only (LichKing-2234/sub2api): Codex turn metadata for usage statistics.
//
// Codex declares on every request which turn it belongs to and how that turn
// was started (x-codex-turn-metadata: turn_id / thread_source / turn_trigger /
// request_kind). Storing those next to each usage row lets an operator count
// how many requests a person started and how many the agent sent on its own.
//
// The values are declared by the client. They are statistics input only and
// must not drive billing, routing or access decisions.
//
// Nothing here runs unless gateway.usage_turn_meta_enabled is true. Rows go to
// the standalone usage_turn_meta table (migrations/253_usage_turn_meta.sql).

const (
	maxCodexTurnMetadataRawBytes = 8192
	maxCodexTurnTokenLength      = 64
)

// CodexTurnMeta holds the turn fields read from one Codex request.
type CodexTurnMeta struct {
	TurnID       string
	SessionID    string
	ThreadSource string
	TurnTrigger  string
	RequestKind  string
	// ThreadID, ParentThreadID and SubagentKind are written by Codex itself when it
	// spawns sub-agents: a sub-agent has its own thread_id but shares the parent's
	// session_id, and carries parent_thread_id plus subagent_kind (e.g. thread_spawn).
	ThreadID       string
	ParentThreadID string
	SubagentKind   string
}

// UsageTurnMeta is one usage_turn_meta row.
type UsageTurnMeta struct {
	RequestID      string
	UserID         int64
	APIKeyID       int64
	SessionID      *string
	TurnID         string
	ThreadSource   *string
	TurnTrigger    *string
	RequestKind    *string
	ThreadID       *string
	ParentThreadID *string
	SubagentKind   *string
	CreatedAt      time.Time
}

// UsageTurnMetaRecorder is implemented by the usage log repository. It is an
// optional interface on purpose: UsageLogRepository and its test doubles stay
// unchanged, and a repository without it simply records nothing.
type UsageTurnMetaRecorder interface {
	// RecordUsageTurnMetaBestEffort must return immediately and never fail the caller.
	RecordUsageTurnMetaBestEffort(ctx context.Context, meta *UsageTurnMeta)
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

// recordUsageTurnMetaBestEffort stores the turn metadata of a usage row that has
// just been written. It only enqueues, and a panic is contained, so billing and
// the response path cannot be affected.
func recordUsageTurnMetaBestEffort(ctx context.Context, repo UsageLogRepository, usageLog *UsageLog, meta *CodexTurnMeta) {
	if repo == nil || usageLog == nil || meta == nil || meta.TurnID == "" {
		return
	}
	recorder, ok := repo.(UsageTurnMetaRecorder)
	if !ok {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			logger.LegacyPrintf("service.usage_turn_meta", "record turn meta panic recovered: %v", r)
		}
	}()

	sessionID := usageLog.SessionID
	if sessionID == nil {
		sessionID = optionalTrimmedStringPtr(meta.SessionID)
	}
	createdAt := usageLog.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	recorder.RecordUsageTurnMetaBestEffort(ctx, &UsageTurnMeta{
		RequestID:      usageLog.RequestID,
		UserID:         usageLog.UserID,
		APIKeyID:       usageLog.APIKeyID,
		SessionID:      sessionID,
		TurnID:         meta.TurnID,
		ThreadSource:   optionalTrimmedStringPtr(meta.ThreadSource),
		TurnTrigger:    optionalTrimmedStringPtr(meta.TurnTrigger),
		RequestKind:    optionalTrimmedStringPtr(meta.RequestKind),
		ThreadID:       optionalTrimmedStringPtr(meta.ThreadID),
		ParentThreadID: optionalTrimmedStringPtr(meta.ParentThreadID),
		SubagentKind:   optionalTrimmedStringPtr(meta.SubagentKind),
		CreatedAt:      createdAt,
	})
}
