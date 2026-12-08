package monitor

// Source host glue: otto-server/src/k8s_monitor_scheduler.rs. Startup is
// explicit: never call this while validating a copied migration profile.
import (
	"context"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/k8s"
	"sort"
	"sync"
	"time"
)

const MonitorScanInterval = 15 * time.Second

type EnabledCollector struct{ ID, UpdatedAt string }
type ReconcilePlan struct {
	Stop  []string
	Start []EnabledCollector
}

func ReconcileCollectors(running map[string]string, enabled []EnabledCollector) ReconcilePlan {
	want := map[string]string{}
	for _, e := range enabled {
		want[e.ID] = e.UpdatedAt
	}
	plan := ReconcilePlan{Stop: []string{}, Start: []EnabledCollector{}}
	for id, stamp := range running {
		if next, ok := want[id]; !ok || next != stamp {
			plan.Stop = append(plan.Stop, id)
		}
	}
	sort.Strings(plan.Stop)
	for _, e := range enabled {
		if stamp, ok := running[e.ID]; !ok || stamp != e.UpdatedAt {
			plan.Start = append(plan.Start, e)
		}
	}
	return plan
}

type LoopRunner interface{ RunLoop(context.Context, string) }
type SupervisorOptions struct {
	Repo   *k8s.MonitorRepo
	Events *events.Bus
	Runner LoopRunner
	Warn   func(error)
}
type Supervisor struct {
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
}

func StartSupervisor(ctx context.Context, o SupervisorOptions) (*Supervisor, error) {
	return startSupervisor(ctx, o, MonitorScanInterval)
}
func startSupervisor(ctx context.Context, o SupervisorOptions, scan time.Duration) (*Supervisor, error) {
	if o.Repo == nil || o.Events == nil || o.Runner == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes supervisor requires repository, events and actual collector"}
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Supervisor{cancel: cancel, done: make(chan struct{})}
	go s.run(ctx, o, scan)
	return s, nil
}
func (s *Supervisor) Close() { s.closeOnce.Do(func() { s.cancel(); <-s.done }) }

type runningCollector struct {
	cancel    context.CancelFunc
	done      chan struct{}
	updatedAt string
}

func (s *Supervisor) run(ctx context.Context, o SupervisorOptions, scan time.Duration) {
	defer close(s.done)
	running := map[string]runningCollector{}
	subscription := o.Events.Subscribe()
	defer subscription.Close()
	stop := func(id string) {
		if r, ok := running[id]; ok {
			delete(running, id)
			r.cancel()
			<-r.done
		}
	}
	// Joining canceled Go goroutines is the ownership equivalent of aborting
	// source tasks and dropping their children; no old loop overlaps replacement.
	defer func() {
		for id := range running {
			stop(id)
		}
	}()
	for {
		if ctx.Err() != nil {
			return
		}
		for id, r := range running {
			select {
			case <-r.done:
				r.cancel()
				delete(running, id)
			default:
			}
		}
		if rows, e := o.Repo.ListEnabled(ctx); e == nil {
			enabled := make([]EnabledCollector, 0, len(rows))
			snapshot := map[string]string{}
			for _, r := range rows {
				enabled = append(enabled, EnabledCollector{r.ClusterID, r.UpdatedAt})
			}
			for id, r := range running {
				snapshot[id] = r.updatedAt
			}
			plan := ReconcileCollectors(snapshot, enabled)
			for _, id := range plan.Stop {
				stop(id)
			}
			for _, entry := range plan.Start {
				child, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() {
					defer close(done)
					// tokio::spawn isolates task panics. Preserve that daemon
					// boundary and let the next scan reap/restart this loop.
					defer func() {
						if value := recover(); value != nil && o.Warn != nil {
							o.Warn(core.Error{Kind: core.Internal, Detail: fmt.Sprintf("Kubernetes monitor collector panicked: %v", value)})
						}
					}()
					o.Runner.RunLoop(child, entry.ID)
				}()
				running[entry.ID] = runningCollector{cancel, done, entry.UpdatedAt}
			}
		} else if o.Warn != nil {
			o.Warn(e)
		}
		deadline := time.Now().Add(scan)
		for {
			if ctx.Err() != nil {
				return
			}
			left := time.Until(deadline)
			if left <= 0 {
				break
			}
			if subscription == nil {
				if monitorSleep(ctx, left) != nil {
					return
				}
				break
			}
			wait, cancel := context.WithDeadline(ctx, deadline)
			event, e := subscription.Recv(wait)
			cancel()
			if e != nil {
				if ctx.Err() != nil {
					return
				}
				if errors.Is(e, context.DeadlineExceeded) {
					break
				}
				if errors.Is(e, events.ErrClosed) {
					subscription = nil
				}
				continue
			}
			// Bus Clone supports both value and pointer variants; TypeName is not
			// used as an unchecked assertion of a trusted deletion payload.
			switch update := event.(type) {
			case events.K8sClusterUpdated:
				if update.Deleted {
					stop(update.ClusterID)
				}
			case *events.K8sClusterUpdated:
				if update.Deleted {
					stop(update.ClusterID)
				}
			}
		}
	}
}
