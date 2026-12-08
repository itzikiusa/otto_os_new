package monitor

import (
	"context"
	"encoding/json"
	"otto/internal/k8s"
	"sync"
)

type snapshotEntry struct {
	stamp    *string
	snapshot *Snapshot
}

// LatestSnapshots is shared by a profile's loop, run-now and dashboard service.
// Published snapshots are immutable borrows, matching source Arc<Snapshot>;
// publishers transfer ownership and readers must not mutate their contents.
type LatestSnapshots struct {
	mu      sync.RWMutex
	entries map[string]snapshotEntry
}

func NewLatestSnapshots() *LatestSnapshots {
	return &LatestSnapshots{entries: map[string]snapshotEntry{}}
}
func (c *LatestSnapshots) Publish(cluster string, stamp *string, snapshot *Snapshot) {
	if snapshot == nil {
		panic("monitor: nil published snapshot")
	}
	if stamp != nil {
		copy := *stamp
		stamp = &copy
	}
	c.mu.Lock()
	c.entries[cluster] = snapshotEntry{stamp: stamp, snapshot: snapshot}
	c.mu.Unlock()
}
func sameStamp(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
func (c *LatestSnapshots) Get(cluster string, stamp *string) *Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry, exists := c.entries[cluster]
	if !exists || !sameStamp(entry.stamp, stamp) {
		return nil
	}
	return entry.snapshot
}
func (c *LatestSnapshots) Forget(cluster string) {
	c.mu.Lock()
	delete(c.entries, cluster)
	c.mu.Unlock()
}
func ParseSnapshot(raw string) Snapshot {
	var snapshot Snapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		return Snapshot{}
	}
	return snapshot
}
func (c *LatestSnapshots) Load(ctx context.Context, repo *k8s.MonitorRepo, cluster string, stamp *string) *Snapshot {
	if snapshot := c.Get(cluster, stamp); snapshot != nil {
		return snapshot
	}
	row, err := repo.GetSnapshotJSON(ctx, cluster)
	if err != nil || row == nil {
		empty := Snapshot{}
		return &empty
	}
	snapshot := ParseSnapshot(row.JSON)
	c.Publish(cluster, row.LastCycleAt, &snapshot)
	return &snapshot
}
