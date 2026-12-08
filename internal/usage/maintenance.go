package usage

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/transcript"
	"time"
)

type maintenanceJob struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (e *Engine) stopMaintenance() {
	if e.maintenance != nil {
		e.maintenance.cancel()
		<-e.maintenance.done
		e.maintenance = nil
	}
}
func (e *Engine) startMaintenance(ch *ClickHouse, days uint32) {
	ctx, cancel := context.WithCancel(e.ctx)
	job := &maintenanceJob{cancel, make(chan struct{})}
	e.maintenance = job
	go func() { defer close(job.done); maybeCompact(ctx, ch, days) }()
}
func maybeCompact(ctx context.Context, ch *ClickHouse, days uint32) {
	marker := transcript.JoinPath(ch.DataDir(), ".usage_compacted_v2")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	count := func() uint64 {
		rows, err := ch.QueryRows(ctx, "SELECT count() AS n FROM usage_accounted")
		if err == nil && len(rows) > 0 {
			if row, ok := rows[0].(map[string]any); ok {
				return sourceAsU64(row["n"])
			}
		}
		return 0
	}
	beforeRows, beforeMB := count(), dirSize(ch.DataDir())/1048576
	slog.Info("usage: one-time compaction starting", "rows", beforeRows, "dir_mb", beforeMB)
	_ = ch.Exec(ctx, AlterTTLSQL(days))
	timeout, cancel := context.WithTimeout(ctx, 30*time.Minute)
	err := ch.Exec(timeout, "OPTIMIZE TABLE usage_events FINAL")
	cancel()
	if err != nil {
		slog.Warn("usage: compaction OPTIMIZE failed (non-fatal; background merges continue)", "error", err)
		return
	}
	_ = ch.Exec(ctx, "OPTIMIZE TABLE system_metrics FINAL")
	afterRows, afterMB := count(), dirSize(ch.DataDir())/1048576
	slog.Info("usage: compaction done", "before_rows", beforeRows, "after_rows", afterRows, "before_mb", beforeMB, "after_mb", afterMB)
	if ctx.Err() != nil {
		return
	}
	if err = os.WriteFile(marker, []byte("ok"), 0644); err != nil {
		slog.Warn("usage: could not write compaction marker", "error", err)
	}
}

// PurgeClaudeTailerRows is the explicit legacy rebuild primitive. It is never
// called by normal journal adoption and only targets the source tailer's rows.
func (e *Engine) PurgeClaudeTailerRows(ctx context.Context, date string) error {
	valid := len(date) == 10
	if valid {
		for i, c := range []byte(date) {
			if i == 4 || i == 7 {
				valid = valid && c == '-'
			} else {
				valid = valid && c >= '0' && c <= '9'
			}
		}
	}
	if !valid {
		return internal(fmt.Sprintf("purge: bad min_event_date %q", date), nil)
	}
	ch := e.ClickHouse()
	if ch == nil {
		return nil
	}
	sql := fmt.Sprintf("ALTER TABLE usage_events DELETE WHERE provider = 'claude' AND kind = 'completion' AND repo_id = '' AND branch = '' AND pr_number = '' AND story_id = '' AND swarm_task_id = '' AND workflow_id = '' AND channel = '' AND review_id = '' AND origin = '' AND event_date >= '%s' SETTINGS mutations_sync = 2", date)
	if err := ch.Exec(ctx, sql); err != nil {
		return err
	}
	e.counters.generation.Add(1)
	return nil
}
