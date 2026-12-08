package gitservice

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

var graphSeeds = struct {
	sync.Mutex
	paths map[string]bool
}{paths: map[string]bool{}}

// SeedCommitGraph is one background native Git cache write per repository.
// Linked worktrees share the main repository's graph; its existing split or
// monolithic graph suppresses subsequent seeds. Fetch maintains it thereafter.
func (g *LocalGit) SeedCommitGraph() {
	if strings.TrimSpace(os.Getenv("OTTO_GIT_COMMIT_GRAPH")) == "0" {
		return
	}
	dot := filepath.Join(g.path, ".git")
	info, err := os.Stat(dot)
	if err != nil || !info.IsDir() {
		return
	}
	for _, name := range []string{"commit-graph", "commit-graphs"} {
		if _, err := os.Stat(filepath.Join(dot, "objects", "info", name)); err == nil {
			return
		}
	}
	graphSeeds.Lock()
	if graphSeeds.paths[g.path] {
		graphSeeds.Unlock()
		return
	}
	graphSeeds.paths[g.path] = true
	graphSeeds.Unlock()
	release := func() { graphSeeds.Lock(); delete(graphSeeds.paths, g.path); graphSeeds.Unlock() }
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		release()
		return
	}
	g.commands.Add(1)
	g.mu.Unlock()
	go func() {
		defer g.commands.Done()
		defer release()
		_, _ = g.capture(g.lifecycle, []string{"commit-graph", "write", "--reachable", "--changed-paths", "--split"}, nil, nil, maintenance, 0, false, nil)
	}()
}

type builtinMonitor struct {
	once      sync.Once
	available bool
}

var builtinMonitors sync.Map

func (g *LocalGit) largeIndexAcceleration(ctx context.Context) bool {
	if os.Getenv("OTTO_GIT_FSMONITOR") != "1" {
		return false
	}
	gd := g.gitDir()
	if gd == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(gd, "index"))
	if err != nil || info.Size() <= 6<<20 {
		return false
	}
	config, _ := os.ReadFile(filepath.Join(gd, "config"))
	if strings.Contains(strings.ToLower(string(config)), "fsmonitor") {
		return false
	}
	value, _ := builtinMonitors.LoadOrStore(g.options.GitBinary, &builtinMonitor{})
	monitor := value.(*builtinMonitor)
	monitor.once.Do(func() {
		text, err := g.RunRead(ctx, []string{"--version"})
		if err != nil {
			return
		}
		parts := strings.Fields(text)
		if len(parts) < 3 {
			return
		}
		version := strings.Split(parts[2], ".")
		if len(version) < 2 {
			return
		}
		major, _ := strconv.ParseUint(version[0], 10, 32)
		minor, _ := strconv.ParseUint(version[1], 10, 32)
		monitor.available = major > 2 || major == 2 && minor >= 37
	})
	return monitor.available
}
