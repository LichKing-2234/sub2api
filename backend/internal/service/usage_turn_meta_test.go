package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const testCodexTurnMetadata = `{"turn_id":"01a2-turn","session_id":"01a2-sess","thread_id":"01a2-child","parent_thread_id":"01a2-sess","subagent_kind":"thread_spawn","thread_source":"subagent","turn_trigger":"composer","request_kind":"turn","installation_id":"ignored"}`

func codexBodyWithTurnMetadata(raw string) []byte {
	body, err := json.Marshal(map[string]any{
		"model":           "m",
		"client_metadata": map[string]string{"x-codex-turn-metadata": raw},
		"input":           []any{},
	})
	if err != nil {
		panic(err)
	}
	return body
}

func TestExtractCodexTurnMetaReadsBodyClientMetadata(t *testing.T) {
	header := http.Header{}
	header.Set("X-Codex-Turn-Metadata", `{"turn_id":"header-turn","turn_trigger":"exec"}`)

	meta := ExtractCodexTurnMeta(header, codexBodyWithTurnMetadata(testCodexTurnMetadata))

	require.Equal(t, &CodexTurnMeta{
		TurnID: "01a2-turn", SessionID: "01a2-sess",
		ThreadSource: "subagent", TurnTrigger: "composer", RequestKind: "turn",
		ThreadID: "01a2-child", ParentThreadID: "01a2-sess", SubagentKind: "thread_spawn",
	}, meta, "the per-request body must win over the header")
}

func TestExtractCodexTurnMetaFallsBackToHeader(t *testing.T) {
	header := http.Header{}
	header.Set("x-codex-turn-metadata", `{"turn_id":"header-turn","turn_trigger":"exec","thread_source":"user"}`)

	meta := ExtractCodexTurnMeta(header, []byte(`{"model":"m","input":[]}`))

	require.NotNil(t, meta)
	require.Equal(t, "header-turn", meta.TurnID)
	require.Equal(t, "exec", meta.TurnTrigger)
	require.Equal(t, "user", meta.ThreadSource)
	require.Empty(t, meta.RequestKind)
}

func TestExtractCodexTurnMetaRejectsUnusableInput(t *testing.T) {
	cases := map[string][]byte{
		"no metadata":     []byte(`{"model":"m"}`),
		"not json":        codexBodyWithTurnMetadata(`turn_id=abc`),
		"not an object":   codexBodyWithTurnMetadata(`["a"]`),
		"missing turn_id": codexBodyWithTurnMetadata(`{"turn_trigger":"composer"}`),
		"unsafe turn_id":  codexBodyWithTurnMetadata(`{"turn_id":"a b"}`),
		"long turn_id":    codexBodyWithTurnMetadata(`{"turn_id":"` + strings.Repeat("a", 65) + `"}`),
		"oversized raw":   codexBodyWithTurnMetadata(`{"turn_id":"t","pad":"` + strings.Repeat("x", maxCodexTurnMetadataRawBytes) + `"}`),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			require.Nil(t, ExtractCodexTurnMeta(nil, body))
		})
	}
	require.Nil(t, ExtractCodexTurnMeta(nil, nil))
}

func TestExtractCodexTurnMetaDropsUnsafeOptionalFields(t *testing.T) {
	meta := ExtractCodexTurnMeta(nil, codexBodyWithTurnMetadata(
		`{"turn_id":"t-1","thread_source":"us\u0000er","turn_trigger":"`+strings.Repeat("c", 65)+`","request_kind":"中文"}`))

	require.NotNil(t, meta)
	require.Equal(t, "t-1", meta.TurnID)
	require.Empty(t, meta.ThreadSource, "control characters are rejected, not stripped")
	require.Empty(t, meta.TurnTrigger, "over-long values are rejected, not truncated")
	require.Empty(t, meta.RequestKind, "non-ASCII values are rejected")
}

func TestSanitizeCodexTurnToken(t *testing.T) {
	require.Equal(t, "automation_heartbeat_scheduled", sanitizeCodexTurnToken(" automation_heartbeat_scheduled "))
	require.Equal(t, "01a215eb-32c6-7442-8a38-e9af0d08eae3", sanitizeCodexTurnToken("01a215eb-32c6-7442-8a38-e9af0d08eae3"))
	require.Equal(t, "a.b:c", sanitizeCodexTurnToken("a.b:c"))
	require.Empty(t, sanitizeCodexTurnToken("a/b"))
	require.Empty(t, sanitizeCodexTurnToken(""))
}

// turnMetaRecordingRepo embeds the interface so only the recorder method is needed.
type turnMetaRecordingRepo struct {
	UsageLogRepository
	got   []*UsageTurnMeta
	panic bool
}

func (r *turnMetaRecordingRepo) RecordUsageTurnMetaBestEffort(_ context.Context, meta *UsageTurnMeta) {
	if r.panic {
		panic("boom")
	}
	r.got = append(r.got, meta)
}

func TestRecordUsageTurnMetaBestEffortBuildsRow(t *testing.T) {
	repo := &turnMetaRecordingRepo{}
	usageSession := "usage-session"
	createdAt := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	usageLog := &UsageLog{RequestID: "req-1", UserID: 7, APIKeyID: 9, SessionID: &usageSession, CreatedAt: createdAt}
	meta := &CodexTurnMeta{TurnID: "t-1", SessionID: "meta-session", ThreadSource: "user", TurnTrigger: "composer",
		ThreadID: "thread-1", SubagentKind: "thread_spawn"}

	recordUsageTurnMetaBestEffort(context.Background(), repo, usageLog, meta)

	require.Len(t, repo.got, 1)
	row := repo.got[0]
	require.Equal(t, "req-1", row.RequestID)
	require.Equal(t, int64(7), row.UserID)
	require.Equal(t, int64(9), row.APIKeyID)
	require.Equal(t, "usage-session", *row.SessionID, "the usage row's session wins")
	require.Equal(t, "t-1", row.TurnID)
	require.Equal(t, "user", *row.ThreadSource)
	require.Equal(t, "composer", *row.TurnTrigger)
	require.Nil(t, row.RequestKind)
	require.Equal(t, "thread-1", *row.ThreadID)
	require.Nil(t, row.ParentThreadID)
	require.Equal(t, "thread_spawn", *row.SubagentKind)
	require.Equal(t, createdAt, row.CreatedAt)
}

func TestRecordUsageTurnMetaBestEffortFallsBackToMetadataSession(t *testing.T) {
	repo := &turnMetaRecordingRepo{}
	recordUsageTurnMetaBestEffort(context.Background(), repo, &UsageLog{RequestID: "r"}, &CodexTurnMeta{TurnID: "t", SessionID: "meta-session"})

	require.Len(t, repo.got, 1)
	require.Equal(t, "meta-session", *repo.got[0].SessionID)
	require.False(t, repo.got[0].CreatedAt.IsZero())
}

func TestRecordUsageTurnMetaBestEffortIsSafeNoOp(t *testing.T) {
	usageLog := &UsageLog{RequestID: "r"}
	meta := &CodexTurnMeta{TurnID: "t"}

	require.NotPanics(t, func() {
		// A repository without the optional recorder records nothing.
		recordUsageTurnMetaBestEffort(context.Background(), &usageLogRepoStubWithoutRecorder{}, usageLog, meta)
		recordUsageTurnMetaBestEffort(context.Background(), nil, usageLog, meta)
		recordUsageTurnMetaBestEffort(context.Background(), &turnMetaRecordingRepo{}, nil, meta)
		recordUsageTurnMetaBestEffort(context.Background(), &turnMetaRecordingRepo{}, usageLog, nil)
		recordUsageTurnMetaBestEffort(context.Background(), &turnMetaRecordingRepo{}, usageLog, &CodexTurnMeta{})
		// A panicking recorder must not reach the billing path.
		recordUsageTurnMetaBestEffort(context.Background(), &turnMetaRecordingRepo{panic: true}, usageLog, meta)
	})
}

type usageLogRepoStubWithoutRecorder struct{ UsageLogRepository }
