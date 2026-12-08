package vault

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func graphParallel(t *testing.T, g *GraphPayload) {
	t.Helper()
	n := len(g.Paths)
	if len(g.Titles) != n || len(g.Flags) != n || len(g.Types) != n || len(g.Services) != n || len(g.TagOff) != n+1 || g.TagOff[n] != uint32(len(g.TagIDs)) || len(g.Edges)%2 != 0 {
		t.Fatal("parallel graph shape", g)
	}
	for _, i := range g.Types {
		if int(i) >= len(g.TypeLabels) {
			t.Fatal("type index", i)
		}
	}
	for _, i := range g.Services {
		if int(i) >= len(g.ServiceLabels) {
			t.Fatal("service index", i)
		}
	}
	for _, i := range g.TagIDs {
		if int(i) >= len(g.TagLabels) {
			t.Fatal("tag index", i)
		}
	}
	for _, i := range g.Edges {
		if int(i) >= n {
			t.Fatal("edge index", i)
		}
	}
	for i := 0; i < n; i++ {
		if g.TagOff[i] > g.TagOff[i+1] {
			t.Fatal("CSR offsets")
		}
	}
}
func graphNode(t *testing.T, g *GraphPayload, path string) int {
	t.Helper()
	for i, p := range g.Paths {
		if p == path {
			return i
		}
	}
	t.Fatal("missing graph node", path, g.Paths)
	return -1
}
func TestSourceGraphFullLocalFlagsCompactAttributesAndBudget(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Graph", &root, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	g, e := eng.Graph(ctx, "w", v.ID, GraphOpts{Ghosts: true, Tags: true})
	if e != nil {
		t.Fatal(e)
	}
	graphParallel(t, g)
	if g.Truncated || contains(g.Paths, "index.md") || contains(g.Paths, "log.md") {
		t.Fatal(g)
	}
	ghost, tag := false, false
	for i, path := range g.Paths {
		if g.Flags[i]&NodeGhost != 0 {
			ghost = true
			if g.TypeLabels[g.Types[i]] != TypeGhost {
				t.Fatal(g)
			}
		}
		if g.Flags[i]&NodeTag != 0 {
			tag = true
			if g.ServiceLabels[g.Services[i]] != ServiceTags {
				t.Fatal(g)
			}
		}
		if path == "assets/arch.png" {
			t.Fatal("source does not synthesize attachment graph nodes")
		}
	}
	if !ghost || !tag {
		t.Fatal(g)
	}
	ai := graphNode(t, g, "services/auth-api.md")
	if g.TypeLabels[g.Types[ai]] != "Service" || g.ServiceLabels[g.Services[ai]] != "services" {
		t.Fatal(g)
	}
	tags := []string{}
	for _, id := range g.TagIDs[g.TagOff[ai]:g.TagOff[ai+1]] {
		tags = append(tags, g.TagLabels[id])
	}
	if !contains(tags, "auth") || !contains(tags, "security") {
		t.Fatal(tags)
	}
	focus := "services/auth-api.md"
	local, e := eng.Graph(ctx, "w", v.ID, GraphOpts{Mode: "local", Path: &focus, Depth: 1})
	if e != nil {
		t.Fatal(e)
	}
	graphParallel(t, local)
	graphNode(t, local, focus)
	graphNode(t, local, "services/orders-api.md")
	limited, e := eng.Graph(ctx, "w", v.ID, GraphOpts{EdgeBudget: 1})
	if e != nil || !limited.Truncated || len(limited.Edges) != 2 {
		t.Fatal(limited, e)
	}
}
func TestSourceGraphTypeCasingAndPruningRemapEveryAttribute(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	for path, body := range map[string]string{"services/legacy-api.md": "---\ntype: service\ntitle: Legacy API\n---\n[[auth-api]]", "stray.md": "# Stray\nNo frontmatter"} {
		if e := os.WriteFile(filepath.Join(root, path), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	v, e := eng.Register(ctx, "w", "Graph", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	g, e := eng.Graph(ctx, "w", v.ID, GraphOpts{Tags: true})
	if e != nil {
		t.Fatal(e)
	}
	graphParallel(t, g)
	count := 0
	for _, label := range g.TypeLabels {
		if asciiLower(label) == "service" {
			count++
		}
	}
	if count != 1 || !contains(g.TypeLabels, TypeUntyped) {
		t.Fatal(g.TypeLabels)
	}
	stray := graphNode(t, g, "stray.md")
	if g.ServiceLabels[g.Services[stray]] != ServiceRoot {
		t.Fatal(g)
	}
	no := false
	pruned, e := eng.Graph(ctx, "w", v.ID, GraphOpts{Tags: true, Orphans: &no})
	if e != nil {
		t.Fatal(e)
	}
	graphParallel(t, pruned)
	if len(pruned.Paths) >= len(g.Paths) || contains(pruned.Paths, "stray.md") {
		t.Fatal(pruned.Paths, g.Paths)
	}
	focus := "services/auth-api.md"
	local, e := eng.Graph(ctx, "w", v.ID, GraphOpts{Mode: "local", Path: &focus, Depth: 1, Tags: true})
	if e != nil {
		t.Fatal(e)
	}
	graphParallel(t, local)
}
func TestSourceLocalGraphIndexedNeighborhoodMatchesAssemblyAndCacheSurvivesBodyOnlyEdit(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	chain := map[string]string{"a.md": "[[b]]", "b.md": "[[c]] [[a]]", "c.md": "[[d]]", "d.md": "end", "x.md": "[[y]]", "y.md": "far away"}
	for p, body := range chain {
		if e := os.WriteFile(filepath.Join(root, p), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	v, e := eng.Register(ctx, "w", "Graph", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	waitScans(t, eng)
	focus := "a.md"
	pairs := func(g *GraphPayload) []string {
		out := []string{}
		for i := 0; i < len(g.Edges); i += 2 {
			out = append(out, g.Paths[g.Edges[i]]+"|"+g.Paths[g.Edges[i+1]])
		}
		sort.Strings(out)
		dedup := []string{}
		for _, v := range out {
			if len(dedup) == 0 || dedup[len(dedup)-1] != v {
				dedup = append(dedup, v)
			}
		}
		return dedup
	}
	for depth := uint64(1); depth <= 3; depth++ {
		o := GraphOpts{Mode: "local", Path: &focus, Depth: depth}
		counter := &countedReader{queryer: eng.store.reader}
		old := eng.store.reader
		eng.store.reader = counter
		indexed, e := eng.graphLocalIndexed(ctx, v.ID, o)
		eng.store.reader = old
		if e != nil || counter.count.Load() > 9 {
			t.Fatal(e, counter.count.Load())
		}
		built, e := eng.graphBuild(ctx, v.ID, o)
		if e != nil || !reflect.DeepEqual(indexed.Paths, built.Paths) || !reflect.DeepEqual(pairs(indexed), pairs(built)) {
			t.Fatal(indexed, built, e)
		}
	}
	hidden := "index.md"
	if _, e = eng.graphLocalIndexed(ctx, v.ID, GraphOpts{Mode: "local", Path: &hidden}); e == nil {
		t.Fatal("reserved focus visible")
	}
	first, e := eng.Graph(ctx, "w", v.ID, GraphOpts{})
	if e != nil {
		t.Fatal(e)
	}
	generation := eng.graphGeneration(v.ID).Load()
	path := filepath.Join(root, "a.md")
	if e = os.WriteFile(path, []byte("[[b]]\nMore prose without a title or extra tags."), 0600); e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	again, e := eng.Graph(ctx, "w", v.ID, GraphOpts{})
	if e != nil || eng.graphGeneration(v.ID).Load() != generation || first != again {
		t.Fatal("body-only change invalidated shared graph", generation, eng.graphGeneration(v.ID).Load(), e)
	}
}

func TestSourceGraphCacheDropsEvictedPayloadReference(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Cache lifetime", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	for i := uint64(1); i <= 6; i++ {
		if _, e = eng.Graph(ctx, "w", v.ID, GraphOpts{EdgeBudget: i}); e != nil {
			t.Fatal(e)
		}
	}
	eng.mu.Lock()
	backing := eng.graphCache[v.ID].entries
	first := backing[0].payload
	eng.mu.Unlock()
	if first == nil {
		t.Fatal("missing populated cache")
	}
	if _, e = eng.Graph(ctx, "w", v.ID, GraphOpts{EdgeBudget: 7}); e != nil {
		t.Fatal(e)
	}
	if backing[0].payload != nil {
		t.Fatal("evicted graph retains a strong reference in the slice backing array")
	}
	eng.mu.Lock()
	entry := eng.graphCache[v.ID]
	eng.mu.Unlock()
	if len(entry.entries) != 6 {
		t.Fatal("cache capacity", len(entry.entries))
	}
}

func TestSourceAPIBodyOnlySaveKeepsGraphAndLinkChangeRebuilds(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Delta graph", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# Before\n[[b]]", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "b.md", "# B", nil); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	first, err := eng.Graph(ctx, "w", v.ID, GraphOpts{})
	if err != nil {
		t.Fatal(err)
	}
	generation, scanClock := eng.graphGeneration(v.ID).Load(), eng.lastScan(v.ID).Load()
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# Before\n[[b]]\n\nMore prose.", nil); err != nil {
		t.Fatal(err)
	}
	again, err := eng.Graph(ctx, "w", v.ID, GraphOpts{})
	if err != nil || again != first || eng.graphGeneration(v.ID).Load() != generation || eng.lastScan(v.ID).Load() != scanClock {
		t.Fatal("body-only save discarded shared graph or postponed scan", err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "a.md", "# Before\nno links now", nil); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := eng.Graph(ctx, "w", v.ID, GraphOpts{})
	if err != nil || rebuilt == first || eng.graphGeneration(v.ID).Load() == generation {
		t.Fatal("link change retained stale graph", err)
	}
}
