package monitor

// Source: monitor/collector.rs run_loop. The host/supervisor owns admission and
// cancellation. This loop owns its actual gateway/forwards until it returns.
import (
	"context"
	"fmt"
	"math"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/k8s"
	"time"
)

func monitorSleep(ctx context.Context, total time.Duration) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	timer := time.NewTimer(max(total, 0))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func largestRetention(ctx context.Context, repo *k8s.MonitorRepo) uint32 {
	rows, e := repo.ListEnabled(ctx)
	if e != nil || len(rows) == 0 {
		return 14
	}
	var largest uint32
	for _, r := range rows {
		largest = max(largest, uint32(min(int64(90), max(int64(1), r.RetentionDays))))
	}
	return largest
}
func saturatingFailure(v uint32) uint32 {
	if v == math.MaxUint32 {
		return v
	}
	return v + 1
}

type loopBaseline struct {
	snapshot *Snapshot
	at       *string
}

func (c *Collector) RunLoop(ctx context.Context, clusterID string) {
	repo := k8s.NewMonitorRepo(c.store)
	schemaReady := false
	var schemaFailures, failures uint32
	s := NewLoopState(k8s.ForwardOptions{Environment: c.options.ProxyOptions.Environment})
	defer s.Close()
	var lastPurge *time.Time
	var last *loopBaseline
	for {
		if ctx.Err() != nil {
			return
		}
		row, e := repo.GetConfig(ctx, clusterID)
		if e != nil || row == nil || !row.Enabled {
			return
		}
		cfg := FromRow(*row)
		cluster, e := k8s.NewClustersRepo(c.store).Get(ctx, clusterID)
		if e != nil {
			return
		}
		interval := time.Duration(max(cfg.IntervalSecs, MinInterval)) * time.Second
		if !schemaReady {
			if !c.sink.Available() {
				status, e := repo.GetStatus(ctx, clusterID)
				if e != nil || status == nil {
					v := k8s.EmptyMonitorStatus(clusterID)
					status = &v
				}
				status.LastError = "usage engine (ClickHouse) is not available"
				_ = repo.UpsertStatus(ctx, *status)
				if c.sleep(ctx, interval) != nil {
					return
				}
				continue
			}
			if e := c.schema.Ensure(ctx, cfg.RetentionDays); e != nil {
				schemaFailures = saturatingFailure(schemaFailures)
				wait := FailureBackoff(interval, schemaFailures)
				status, e2 := repo.GetStatus(ctx, clusterID)
				if e2 != nil || status == nil {
					v := k8s.EmptyMonitorStatus(clusterID)
					status = &v
				}
				status.LastError = fmt.Sprintf("monitor storage initialization failed: %v", e)
				_ = repo.UpsertStatus(ctx, *status)
				c.warn(e)
				if c.sleep(ctx, wait) != nil {
					return
				}
				continue
			}
			_ = c.sink.Exec(ctx, AlterTTLSQL(max(cfg.RetentionDays, largestRetention(ctx, repo))))
			schemaReady = true
		}
		if last == nil {
			if meta, e := repo.GetStatusMeta(ctx, clusterID); e == nil && meta != nil {
				last = &loopBaseline{c.latest.Load(ctx, repo, clusterID, meta.LastCycleAt), meta.LastCycleAt}
			}
		}
		previous := Snapshot{}
		var previousAt *chronotime.Time
		if last != nil {
			previous = *last.snapshot
			if last.at != nil {
				if at, e := chronotime.ParseRFC3339(*last.at); e == nil {
					previousAt = &at
				}
			}
		}
		out := c.RunCycleWith(ctx, cluster, cfg, previous, previousAt, s)
		// The source supervisor sets its flag AND aborts the task. A canceled
		// cycle cannot be persisted or announced as a completed cycle.
		if ctx.Err() != nil {
			return
		}
		ok := out.Status.LastOKAt != nil
		current := out.Snapshot
		var baseline *Snapshot
		if last != nil {
			baseline = last.snapshot
		}
		if _, e := storeStatus(ctx, repo, out.Status, current, baseline); e == nil {
			snapshot := current
			if snapshot == nil {
				snapshot = baseline
			}
			if snapshot == nil {
				v := Snapshot{}
				snapshot = &v
			}
			c.latest.Publish(clusterID, out.Status.LastCycleAt, snapshot)
			last = &loopBaseline{snapshot, out.Status.LastCycleAt}
		} else {
			c.warn(e)
			last = nil
		}
		_, _ = c.events.Publish(events.K8sMonitorCycle{ClusterID: clusterID, Ok: ok, PodsScraped: uint32(max(out.Status.PodsScraped, 0)), PodsFailed: uint32(max(out.Status.PodsFailed, 0)), CycleMs: uint64(max(out.Status.CycleMS, 0))})
		if ok && (lastPurge == nil || time.Since(*lastPurge) >= purgeEvery) {
			now := time.Now()
			lastPurge = &now
			if NeedsPurge(cfg.RetentionDays, largestRetention(ctx, repo)) {
				if cutoff, e := c.options.Now().CheckedAdd(chronotime.DeltaFromDuration(-time.Duration(cfg.RetentionDays) * 24 * time.Hour)); e == nil {
					date := cutoff.RFC3339()
					for i, b := range date {
						if b == 'T' {
							date = date[:i]
							break
						}
					}
					for _, sql := range PurgeClusterSQL(clusterID, &date) {
						c.warn(c.sink.Exec(ctx, sql))
					}
				}
			}
		}
		var wait time.Duration
		if out.Unreachable {
			failures = saturatingFailure(failures)
			wait = FailureBackoff(interval, failures)
		} else {
			failures = 0
			elapsed := time.Duration(max(out.Status.CycleMS, 0)) * time.Millisecond
			wait = max(interval-elapsed, 0)
		}
		if c.sleep(ctx, wait) != nil {
			return
		}
	}
}
