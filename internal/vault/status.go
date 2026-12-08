package vault

import (
	"context"
	"otto/internal/gitcmd"
	"otto/internal/gitrun"
	"sort"
	"strings"
	"sync"
	"time"
)

type statusCountsEntry struct {
	generation, graph int64
	counts            StatusCounts
}
type trackedEntry struct {
	at   time.Time
	dirs []string
}

var trackedRecoveryCache = struct {
	sync.Mutex
	entries map[string]trackedEntry
}{entries: map[string]trackedEntry{}}

func trackedRecovery(ctx context.Context, root string) []string {
	if ctx.Err() != nil {
		return []string{}
	}
	trackedRecoveryCache.Lock()
	cached, ok := trackedRecoveryCache.entries[root]
	trackedRecoveryCache.Unlock()
	if ok && time.Since(cached.at) < 300*time.Second {
		return append([]string{}, cached.dirs...)
	}
	cmd := gitcmd.HardenedCommand(ctx, "-C", root, "ls-files", "-z", "--", ".otto-history", ".trash")
	raw, err := gitrun.Output(ctx, cmd)
	if ctx.Err() != nil {
		return []string{}
	}
	dirs := []string{}
	if err == nil {
		for _, path := range strings.Split(string(raw), "\x00") {
			if path == "" {
				continue
			}
			first, _, _ := strings.Cut(path, "/")
			first = lossyUTF8([]byte(first))
			if !contains(dirs, first) {
				dirs = append(dirs, first)
			}
		}
		sort.Strings(dirs)
	}
	trackedRecoveryCache.Lock()
	trackedRecoveryCache.entries[root] = trackedEntry{time.Now(), append([]string{}, dirs...)}
	trackedRecoveryCache.Unlock()
	return dirs
}
func (e *Engine) Status(ctx context.Context, ws string, id int64) (VaultStatus, error) {
	done, err := e.admit()
	if err != nil {
		return VaultStatus{}, err
	}
	defer done()
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return VaultStatus{}, err
	}
	e.EnsureFresh(id)
	generation, graph := e.generation(id).Load(), e.graphGeneration(id).Load()
	var cached *StatusCounts
	e.mu.Lock()
	entry, ok := e.statusCounts[id]
	if ok && entry.generation == generation && entry.graph == graph {
		counts := entry.counts
		cached = &counts
	}
	e.mu.Unlock()
	status, counts, err := e.store.StatusWithMetadata(ctx, v, cached)
	if err != nil {
		return status, err
	}
	if cached == nil {
		e.mu.Lock()
		if e.statusCounts == nil {
			e.statusCounts = map[int64]statusCountsEntry{}
		}
		e.statusCounts[id] = statusCountsEntry{generation, graph, counts}
		e.mu.Unlock()
	}
	g, gg := decimal(generation), decimal(graph)
	status.Generation = &g
	status.GraphGeneration = &gg
	status.TrackedRecovery = trackedRecovery(ctx, v.RootPath)
	return status, nil
}
