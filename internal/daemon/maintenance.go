package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/retention"
	"otto/internal/sessionmanager"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workflows"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type maintenanceHostOptions struct {
	Manager   *sessionmanager.Manager
	Workflows *workflows.Store
	// Package-private source clock seam; public settings cannot retime retention.
	wait func(context.Context, time.Duration) bool
}
type maintenanceRuntime struct {
	store            *state.Store
	auth             *auth.Repo
	settings         *settings.SettingsRepo
	retention        *retention.Repo
	manager          *sessionmanager.Manager
	workflows        *workflows.Store
	dir              string
	ctx              context.Context
	cancel           context.CancelFunc
	wait             func(context.Context, time.Duration) bool
	mu               sync.Mutex
	started, closed  bool
	workers          sync.WaitGroup
	once             sync.Once
	compactionLogged bool // data loop alone owns this source one-time log state
}

func composeMaintenance(parent context.Context, store *state.Store, tokens *auth.Repo, bus *events.Bus, o maintenanceHostOptions) (*maintenanceRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || o.Manager == nil || !o.Manager.DependenciesMatch(store, bus) || o.Workflows == nil || !o.Workflows.UsesStore(store) {
		return nil, errors.New("maintenance requires explicit lifetime and actual same-state auth/manager/events/workflows")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	wait := o.wait
	if wait == nil {
		wait = waitMaintenance
	}
	ctx, cancel := context.WithCancel(parent)
	return &maintenanceRuntime{store: store, auth: tokens, settings: settings.New(store), retention: retention.New(store), manager: o.Manager, workflows: o.Workflows, dir: dir, ctx: ctx, cancel: cancel, wait: wait}, nil
}
func (r *maintenanceRuntime) Start(ctx context.Context) error {
	if ctx == nil {
		return errors.New("maintenance startup requires a lifetime")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return errors.New("maintenance service shutting down")
	}
	if e := refuseValidationOnly(r.dir); e != nil {
		return e
	}
	if r.started {
		return nil
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	r.started = true
	r.workers.Add(2)
	go func() {
		defer r.workers.Done()
		for r.ctx.Err() == nil {
			r.dataPass(r.ctx)
			if !r.wait(r.ctx, time.Hour) {
				return
			}
		}
	}()
	go func() {
		defer r.workers.Done()
		for r.ctx.Err() == nil {
			r.workflowPass(r.ctx)
			if !r.wait(r.ctx, 24*time.Hour) {
				return
			}
		}
	}()
	return nil
}
func (r *maintenanceRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() { r.mu.Lock(); r.closed = true; r.cancel(); r.mu.Unlock(); r.workers.Wait() })
}
func waitMaintenance(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
func (r *maintenanceRuntime) dataPass(ctx context.Context) {
	raw, _ := r.settings.Get(ctx, retention.SettingKey)
	if ctx.Err() != nil {
		return
	}
	report, e := r.retention.Prune(ctx, retention.FromSetting(raw))
	if ctx.Err() != nil {
		return
	}
	if e != nil {
		slog.Warn("retention prune failed", "error", e)
	} else if report.Total() > 0 {
		slog.Info("retention pruned rows", "report", report)
	}
	n, e := r.auth.PurgeExpired(ctx, 7)
	if ctx.Err() != nil {
		return
	}
	if e != nil {
		slog.Warn("expired auth-session purge failed", "error", e)
	} else if n > 0 {
		slog.Info("retention purged expired auth sessions", "count", n)
	}
	hourly, e := state.MaintenanceHourly(ctx, r.store)
	if ctx.Err() != nil {
		return
	}
	if e != nil {
		slog.Warn("db maintenance failed", "error", e)
	} else {
		if hourly.CheckpointFellBack {
			slog.Debug("db maintenance: WAL busy, ran a PASSIVE checkpoint")
		}
		if hourly.VacuumedPages > 0 {
			slog.Info("db maintenance reclaimed pages", "pages", hourly.VacuumedPages)
		}
	}
	stats, e := state.MaintenanceStats(ctx, r.store)
	if e != nil || ctx.Err() != nil || !state.NeedsCompaction(stats) {
		return
	}
	live := stats.SizeBytes() - stats.FreeBytes()
	if live > state.BootCompactMaxLiveBytes {
		if !r.compactionLogged {
			r.compactionLogged = true
			slog.Info("db maintenance: compacting offline at next start; no write stall", "free_bytes", stats.FreeBytes(), "size_bytes", stats.SizeBytes(), "estimated_ms", max(500, max(0, live)*1000/(150*1024*1024)))
		}
		return
	}
	if r.manager.LiveCount() == 0 {
		report, e := state.MaintenanceCompact(ctx, r.store)
		if ctx.Err() != nil {
			return
		}
		if e != nil {
			slog.Warn("db auto-compaction failed", "error", e)
		} else {
			slog.Info("db auto-compacted", "report", report)
		}
	}
}
func (r *maintenanceRuntime) workflowPass(ctx context.Context) {
	ids, e := r.workflows.PruneRuns(ctx, 200, 30)
	if ctx.Err() != nil {
		return
	}
	if e != nil {
		slog.Warn("workflow run retention failed", "error", e)
		return
	}
	if len(ids) == 0 {
		return
	}
	dirs := maintenanceRemoveContexts(ctx, filepath.Join(r.dir, "workflow-context"), ids)
	slog.Info("retention pruned workflow runs", "runs", len(ids), "context_dirs", dirs)
}

// Exact source confine_join Unix lexical policy, including empty/CurDir and
// literal backslash components. Do not replace it with a canonical-root fence.
func maintenanceContextDir(root, candidate string) (string, bool) {
	if strings.HasPrefix(candidate, "/") || !utf8.ValidString(candidate) {
		return "", false
	}
	out := root
	for _, part := range strings.Split(candidate, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			return "", false
		}
		if strings.IndexByte(part, 0) >= 0 {
			return "", false
		}
		out = strings.TrimRight(out, "/") + "/" + part
	}
	return out, true
}
func maintenanceRemoveContexts(ctx context.Context, root string, ids []string) int {
	n := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return n
		}
		dir, ok := maintenanceContextDir(root, id)
		if !ok {
			continue
		}
		info, e := os.Stat(dir)
		if e == nil && info.IsDir() {
			if os.RemoveAll(dir) == nil {
				n++
			}
		}
	}
	return n
}
