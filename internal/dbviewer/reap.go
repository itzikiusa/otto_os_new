package dbviewer

import (
	"context"
	"otto/internal/dbdrivers/model"
	"time"
)

// ReapIdle releases ready cached SSH owners unused for the source 30-minute
// window. An admitted operation keeps its independent lease until it exits.
func (s *Service) ReapIdle() int { return s.tunnels.reapIdle() }

// ReapIdleHandles is called by the host's periodic reaper. Driver eviction
// sweeps engine-owned derived caches; shared graph/completion snapshots expire
// on this same tick, even when no new database request arrives.
func (s *Service) ReapIdleHandles(ctx context.Context) int {
	s.graphs.sweep()
	s.completions.Sweep()
	count := 0
	for _, engine := range []model.Engine{model.Mysql, model.Postgres, model.Redis, model.Mongodb, model.Clickhouse} {
		count += s.registry.drivers[engine].EvictIdle(ctx, 30*time.Minute)
	}
	return count
}
