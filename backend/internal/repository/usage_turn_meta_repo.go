package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Fork-only (LichKing-2234/sub2api): best-effort writer and 90-day janitor for
// usage_turn_meta (migrations/253_usage_turn_meta.sql). Nothing here touches
// usage_logs. No goroutine starts until the first row is recorded, which only
// happens when gateway.usage_turn_meta_enabled is on.

// Tunables are variables so tests can shrink them.
var (
	usageTurnMetaQueueCap        = 8192
	usageTurnMetaBatchMaxSize    = 256
	usageTurnMetaFlushInterval   = 50 * time.Millisecond
	usageTurnMetaWriteTimeout    = 5 * time.Second
	usageTurnMetaRetention       = 90 * 24 * time.Hour
	usageTurnMetaJanitorDelay    = time.Minute
	usageTurnMetaJanitorInterval = 6 * time.Hour
	usageTurnMetaJanitorBatch    = 5000
	usageTurnMetaJanitorMaxLoops = 2000
	usageTurnMetaJanitorTimeout  = 30 * time.Second
	usageTurnMetaWarnEvery       = time.Minute
)

const (
	usageTurnMetaInsertColumns = 12
	usageTurnMetaInsertPrefix  = "INSERT INTO usage_turn_meta (request_id, user_id, api_key_id, session_id, turn_id, thread_source, turn_trigger, request_kind, thread_id, parent_thread_id, subagent_kind, created_at) VALUES "
	usageTurnMetaCleanupSQL    = "DELETE FROM usage_turn_meta WHERE id IN (SELECT id FROM usage_turn_meta WHERE created_at < $1 LIMIT $2)"
)

var _ service.UsageTurnMetaRecorder = (*usageLogRepository)(nil)

// One writer per *sql.DB, so usageLogRepository needs no new fields.
var usageTurnMetaWriters sync.Map // map[*sql.DB]*usageTurnMetaWriter

type usageTurnMetaWriter struct {
	db       *sql.DB
	ch       chan *service.UsageTurnMeta
	dropped  atomic.Int64
	failed   atomic.Int64
	lastWarn atomic.Int64
}

// RecordUsageTurnMetaBestEffort enqueues one row and returns at once. When the
// queue is full the row is dropped and counted; it never waits on the database.
func (r *usageLogRepository) RecordUsageTurnMetaBestEffort(_ context.Context, meta *service.UsageTurnMeta) {
	if r == nil || r.db == nil || meta == nil || strings.TrimSpace(meta.TurnID) == "" {
		return
	}
	usageTurnMetaWriterFor(r.db).enqueue(meta)
}

func usageTurnMetaWriterFor(db *sql.DB) *usageTurnMetaWriter {
	if v, ok := usageTurnMetaWriters.Load(db); ok {
		return v.(*usageTurnMetaWriter)
	}
	w := newUsageTurnMetaWriter(db)
	actual, loaded := usageTurnMetaWriters.LoadOrStore(db, w)
	if loaded {
		return actual.(*usageTurnMetaWriter)
	}
	go w.runWriter()
	go w.runJanitor()
	return w
}

func newUsageTurnMetaWriter(db *sql.DB) *usageTurnMetaWriter {
	return &usageTurnMetaWriter{db: db, ch: make(chan *service.UsageTurnMeta, usageTurnMetaQueueCap)}
}

func (w *usageTurnMetaWriter) enqueue(meta *service.UsageTurnMeta) bool {
	select {
	case w.ch <- meta:
		return true
	default:
		dropped := w.dropped.Add(1)
		w.warnf("usage_turn_meta queue full, row dropped (dropped_total=%d)", dropped)
		return false
	}
}

func (w *usageTurnMetaWriter) runWriter() {
	ticker := time.NewTicker(usageTurnMetaFlushInterval)
	defer ticker.Stop()
	batch := make([]*service.UsageTurnMeta, 0, usageTurnMetaBatchMaxSize)
	for {
		select {
		case meta := <-w.ch:
			batch = append(batch, meta)
			if len(batch) >= usageTurnMetaBatchMaxSize {
				w.flush(batch)
				batch = batch[:0]
			}
		case <-ticker.C:
			if len(batch) > 0 {
				w.flush(batch)
				batch = batch[:0]
			}
		}
	}
}

// flush writes one batch. On failure the batch is dropped and counted; nothing
// is retried, so a broken table can never build up memory or block callers.
func (w *usageTurnMetaWriter) flush(batch []*service.UsageTurnMeta) {
	if len(batch) == 0 {
		return
	}
	query, args := buildUsageTurnMetaInsert(batch)
	ctx, cancel := context.WithTimeout(context.Background(), usageTurnMetaWriteTimeout)
	defer cancel()
	if _, err := w.db.ExecContext(ctx, query, args...); err != nil {
		failed := w.failed.Add(int64(len(batch)))
		w.warnf("usage_turn_meta batch insert failed, rows dropped (rows=%d failed_total=%d): %v", len(batch), failed, err)
	}
}

func buildUsageTurnMetaInsert(batch []*service.UsageTurnMeta) (string, []any) {
	var b strings.Builder
	b.WriteString(usageTurnMetaInsertPrefix)
	args := make([]any, 0, len(batch)*usageTurnMetaInsertColumns)
	for i, m := range batch {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteByte('(')
		for j := 1; j <= usageTurnMetaInsertColumns; j++ {
			if j > 1 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "$%d", i*usageTurnMetaInsertColumns+j)
		}
		b.WriteByte(')')
		createdAt := m.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now()
		}
		args = append(args,
			m.RequestID, m.UserID, m.APIKeyID, nullString(m.SessionID), m.TurnID,
			nullString(m.ThreadSource), nullString(m.TurnTrigger), nullString(m.RequestKind),
			nullString(m.ThreadID), nullString(m.ParentThreadID), nullString(m.SubagentKind), createdAt,
		)
	}
	return b.String(), args
}

func (w *usageTurnMetaWriter) runJanitor() {
	timer := time.NewTimer(usageTurnMetaJanitorDelay)
	defer timer.Stop()
	for range timer.C {
		w.cleanup(time.Now().Add(-usageTurnMetaRetention))
		timer.Reset(usageTurnMetaJanitorInterval)
	}
}

// cleanup deletes rows older than cutoff in small batches, so each statement is
// short and only row locks on this table are taken.
func (w *usageTurnMetaWriter) cleanup(cutoff time.Time) int64 {
	var total int64
	for i := 0; i < usageTurnMetaJanitorMaxLoops; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), usageTurnMetaJanitorTimeout)
		res, err := w.db.ExecContext(ctx, usageTurnMetaCleanupSQL, cutoff, usageTurnMetaJanitorBatch)
		cancel()
		if err != nil {
			w.warnf("usage_turn_meta cleanup stopped after deleting %d rows: %v", total, err)
			return total
		}
		n, _ := res.RowsAffected()
		total += n
		if n < int64(usageTurnMetaJanitorBatch) {
			break
		}
	}
	if total > 0 {
		logger.LegacyPrintf("repository.usage_turn_meta", "deleted %d rows older than %s", total, cutoff.UTC().Format(time.RFC3339))
	}
	return total
}

// warnf logs at most once per usageTurnMetaWarnEvery.
func (w *usageTurnMetaWriter) warnf(format string, args ...any) {
	now := time.Now().UnixNano()
	last := w.lastWarn.Load()
	if last != 0 && now-last < int64(usageTurnMetaWarnEvery) {
		return
	}
	if !w.lastWarn.CompareAndSwap(last, now) {
		return
	}
	logger.LegacyPrintf("repository.usage_turn_meta", format, args...)
}
