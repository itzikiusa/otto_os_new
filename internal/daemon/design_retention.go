package daemon

import (
	"context"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/designhall"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const designRetentionFirstRun = 600 * time.Second
const designRetentionCheckEvery = 3600 * time.Second

// Capture only source keys; getenv selects the first duplicate and Rust
// env::var rejects non-Unicode values without falling back to a later entry.
func captureDesignRetentionConfig(environment []string) designhall.SchedulerConfig {
	values := map[string]string{}
	seen := map[string]bool{}
	for _, entry := range environment {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || seen[key] {
			continue
		}
		switch key {
		case "OTTO_DESIGN_AUTO_PRUNE", "OTTO_DESIGN_PRUNE_WINDOW_SECS", "OTTO_DESIGN_PRUNE_MIN_AGE_SECS":
			seen[key] = true
			if utf8.ValidString(value) {
				values[key] = value
			}
		}
	}
	return designhall.SchedulerConfigFromLookup(func(key string) (string, bool) { value, ok := values[key]; return value, ok })
}

// Clock/domain seams are package-private test adapters, never request settings.
// Production borrows the selected profile's actual service and prune policy.
type designRetention struct {
	config  designhall.SchedulerConfig
	wait    func(context.Context, time.Duration) bool
	mono    func() time.Time
	now     func() chronotime.Time
	setting func(context.Context) (bool, error)
	last    func() *chronotime.Time
	run     func(context.Context, designhall.SchedulerConfig) (designhall.PruneReport, error)
}

func newDesignRetention(service *designhall.Service, config designhall.SchedulerConfig) *designRetention {
	return &designRetention{config: config, wait: waitMaintenance, mono: time.Now, now: chronotime.Now, setting: service.AutoTidySetting, last: func() *chronotime.Time {
		if last := designhall.LastScheduledPrune(); last != nil {
			if at, e := chronotime.ParseRFC3339(last.At); e == nil {
				return &at
			}
		}
		return nil
	}, run: service.RunScheduledOnce}
}

// The caller holds its admission mutex, fencing Add against Close/Wait.
func (r *designRetention) start(ctx context.Context, work *sync.WaitGroup) {
	if r.config.Forced != nil && !*r.config.Forced {
		slog.Info("design: auto-tidy disabled by OTTO_DESIGN_AUTO_PRUNE=0")
		return
	}
	work.Add(1)
	go func() { defer work.Done(); r.loop(ctx) }()
}
func (r *designRetention) loop(ctx context.Context) {
	if !r.wait(ctx, designRetentionFirstRun) || ctx.Err() != nil {
		return
	}
	next := r.mono()
	for {
		delay := next.Sub(r.mono())
		if delay < 0 {
			delay = 0
		}
		if !r.wait(ctx, delay) || ctx.Err() != nil {
			return
		}
		// Exact Tokio1.53.1 interval Delay semantics: only misses over5ms reset
		// phase to now. One overdue tick is immediate; no burst catch-up loop.
		tick := r.mono()
		if tick.After(next.Add(5 * time.Millisecond)) {
			next = tick.Add(designRetentionCheckEvery)
		} else {
			next = next.Add(designRetentionCheckEvery)
		}
		on, e := r.setting(ctx)
		if e != nil {
			on = false
		}
		if !designhall.RetentionDue(r.config.Effective(on), r.last(), r.now()) {
			continue
		}
		report, e := r.run(ctx, r.config)
		if e != nil {
			if ctx.Err() == nil {
				slog.Warn("design: auto-tidy failed", "error", e)
			}
			continue
		}
		if len(report.Versions) > 0 {
			slog.Info("design: auto-tidy squashed old autosaves", "versions", len(report.Versions), "blobs", len(report.Blobs))
		}
	}
}
