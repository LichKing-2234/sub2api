package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func turnMetaRow(turnID string) *service.UsageTurnMeta {
	session, source, trigger := "sess-1", "user", "composer"
	thread, parent, kind := "thread-"+turnID, "sess-1", "thread_spawn"
	return &service.UsageTurnMeta{
		RequestID: "req-" + turnID, UserID: 7, APIKeyID: 9, SessionID: &session,
		TurnID: turnID, ThreadSource: &source, TurnTrigger: &trigger,
		ThreadID: &thread, ParentThreadID: &parent, SubagentKind: &kind,
		CreatedAt: time.Unix(1700000000, 0).UTC(),
	}
}

func TestBuildUsageTurnMetaInsertNumbersPlaceholders(t *testing.T) {
	query, args := buildUsageTurnMetaInsert([]*service.UsageTurnMeta{turnMetaRow("a"), turnMetaRow("b")})

	require.True(t, strings.HasPrefix(query, usageTurnMetaInsertPrefix))
	require.Contains(t, query, "($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12), ($13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24)")
	require.Len(t, args, 24)
	require.Equal(t, "req-a", args[0])
	require.Equal(t, sql.NullString{String: "sess-1", Valid: true}, args[3])
	require.Equal(t, sql.NullString{}, args[7], "request_kind is NULL when absent")
	require.NotContains(t, strings.ToLower(query), "usage_logs")
}

func TestUsageTurnMetaWriterFlushInsertsBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	w := newUsageTurnMetaWriter(db)

	mock.ExpectExec(regexp.QuoteMeta(usageTurnMetaInsertPrefix)).
		WithArgs("req-a", int64(7), int64(9), "sess-1", "a", "user", "composer", nil,
			"thread-a", "sess-1", "thread_spawn", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	w.flush([]*service.UsageTurnMeta{turnMetaRow("a")})

	require.NoError(t, mock.ExpectationsWereMet())
	require.Zero(t, w.failed.Load())
}

func TestUsageTurnMetaWriterFlushFailureDropsBatchWithoutRetry(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	w := newUsageTurnMetaWriter(db)

	mock.ExpectExec(regexp.QuoteMeta(usageTurnMetaInsertPrefix)).
		WillReturnError(errors.New(`relation "usage_turn_meta" does not exist`))
	w.flush([]*service.UsageTurnMeta{turnMetaRow("a"), turnMetaRow("b")})

	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, int64(2), w.failed.Load(), "one attempt, the whole batch counted once")
}

func TestUsageTurnMetaWriterCleanupDeletesInBatches(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	prev := usageTurnMetaJanitorBatch
	usageTurnMetaJanitorBatch = 2
	t.Cleanup(func() { usageTurnMetaJanitorBatch = prev })
	w := newUsageTurnMetaWriter(db)
	cutoff := time.Now().Add(-usageTurnMetaRetention)

	q := regexp.QuoteMeta(usageTurnMetaCleanupSQL)
	mock.ExpectExec(q).WithArgs(cutoff, 2).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(q).WithArgs(cutoff, 2).WillReturnResult(sqlmock.NewResult(0, 1))

	require.Equal(t, int64(3), w.cleanup(cutoff))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageTurnMetaWriterDropsWhenQueueIsFull(t *testing.T) {
	w := &usageTurnMetaWriter{ch: make(chan *service.UsageTurnMeta, 1)}
	require.True(t, w.enqueue(turnMetaRow("a")))
	require.False(t, w.enqueue(turnMetaRow("b")))
	require.Equal(t, int64(1), w.dropped.Load())
}

func TestRecordUsageTurnMetaBestEffortWithoutDBIsNoop(t *testing.T) {
	var nilRepo *usageLogRepository
	require.NotPanics(t, func() {
		(&usageLogRepository{}).RecordUsageTurnMetaBestEffort(context.Background(), turnMetaRow("a"))
		(&usageLogRepository{}).RecordUsageTurnMetaBestEffort(context.Background(), nil)
		nilRepo.RecordUsageTurnMetaBestEffort(context.Background(), turnMetaRow("a"))
	})
}
