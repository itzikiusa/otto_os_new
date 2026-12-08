package vault

import (
	"context"
	"otto/internal/core"
	"sort"
)

type graphKey struct {
	mode, path          string
	hasPath             bool
	depth               uint64
	tags                bool
	orphans, hasOrphans bool
	reserved, ghosts    bool
	budget              uint64
}

func makeGraphKey(o GraphOpts) graphKey {
	k := graphKey{mode: o.Mode, depth: o.Depth, tags: o.Tags, reserved: o.Reserved, ghosts: o.Ghosts, budget: o.EdgeBudget}
	if o.Path != nil {
		k.hasPath = true
		k.path = *o.Path
	}
	if o.Orphans != nil {
		k.hasOrphans = true
		k.orphans = *o.Orphans
	}
	return k
}

type cachedGraph struct {
	key     graphKey
	payload *GraphPayload
}
type graphCacheEntry struct {
	generation int64
	entries    []cachedGraph
}

// Graph returns the source's shared immutable graph view. Callers must not
// mutate its fields or slices; generation caching deliberately shares them.
func (e *Engine) Graph(ctx context.Context, ws string, id int64, o GraphOpts) (*GraphPayload, error) {
	done, err := e.admit()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, err = e.getScoped(ctx, ws, id); err != nil {
		return nil, err
	}
	e.EnsureFresh(id)
	return e.graphCached(ctx, id, o)
}
func (e *Engine) graphCached(ctx context.Context, id int64, o GraphOpts) (*GraphPayload, error) {
	key := makeGraphKey(o)
	generation := e.graphGeneration(id)
	gen := generation.Load()
	e.mu.Lock()
	if c, ok := e.graphCache[id]; ok && c.generation == gen {
		for _, entry := range c.entries {
			if entry.key == key {
				e.mu.Unlock()
				return entry.payload, nil
			}
		}
	}
	e.mu.Unlock()
	var built *GraphPayload
	var err error
	if o.Mode == "local" && !o.Ghosts && !o.Tags {
		built, err = e.graphLocalIndexed(ctx, id, o)
	} else {
		built, err = e.graphBuild(ctx, id, o)
	}
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if generation.Load() != gen {
		e.mu.Unlock()
		return built, nil
	}
	if e.graphCache == nil {
		e.graphCache = map[int64]graphCacheEntry{}
	}
	entry, ok := e.graphCache[id]
	if !ok || entry.generation != gen {
		entry = graphCacheEntry{generation: gen}
	}
	kept := entry.entries[:0]
	for _, c := range entry.entries {
		if c.key != key {
			kept = append(kept, c)
		}
	}
	entry.entries = kept
	if len(entry.entries) >= 6 {
		entry.entries[0] = cachedGraph{}
		entry.entries = entry.entries[1:]
	}
	entry.entries = append(entry.entries, cachedGraph{key, built})
	e.graphCache[id] = entry
	e.mu.Unlock()
	return built, nil
}
func (e *Engine) graphBuild(ctx context.Context, id int64, o GraphOpts) (*GraphPayload, error) {
	if o.Mode == "local" {
		if o.Path == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "local graph requires `path`"}
		}
		if _, err := checkRel(*o.Path); err != nil {
			return nil, err
		}
	}
	project := e.options.ProjectGraph
	if project != nil && o.Mode != "local" {
		rows, err := e.store.graphSnapshot(ctx, id, o.Ghosts)
		if err != nil {
			return nil, err
		}
		if rows.fitsUntruncatedGraph(o) {
			projected, err := project(ctx, rows, o)
			if err == nil && validGraphProjection(projected, rows) {
				e.options.Logger.DebugContext(ctx, "Vault graph worker projected saved index", "operation", "plugin.vault.graph.project")
				return projected, nil
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		return assembleGraph(rows.Notes, rows.Edges, rows.Tags, rows.Ghosts, o)
	}
	rows, err := e.store.graphRows(ctx, id, o.Ghosts)
	if err != nil {
		return nil, err
	}
	return assembleGraph(rows.Notes, rows.Edges, rows.Tags, rows.Ghosts, o)
}
func (e *Engine) graphLocalIndexed(ctx context.Context, id int64, o GraphOpts) (*GraphPayload, error) {
	if o.Path == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "local graph requires `path`"}
	}
	focus, err := checkRel(*o.Path)
	if err != nil {
		return nil, err
	}
	visible := func(m *NoteAttributes) bool { return m != nil && (o.Reserved || !m.Reserved) }
	meta := map[string]*NoteAttributes{}
	initial, err := e.store.NotesMetaFor(ctx, id, []string{focus})
	if err != nil {
		return nil, err
	}
	for _, v := range initial {
		meta[v.Path] = v.Meta
	}
	if !visible(meta[focus]) {
		return nil, core.Error{Kind: core.NotFound, Detail: "note " + focus}
	}
	keep := []string{focus}
	seen := map[string]bool{focus: true}
	edges := map[LinkPair]bool{}
	frontier := []string{focus}
	depth := min(max(o.Depth, 1), 3)
	for d := uint64(0); d < depth; d++ {
		if len(frontier) == 0 {
			break
		}
		pairs, err := e.store.LinkNeighbors(ctx, id, frontier)
		if err != nil {
			return nil, err
		}
		freshSet := map[string]bool{}
		for _, p := range pairs {
			for _, n := range []string{p.Source, p.Destination} {
				if _, known := meta[n]; !known {
					freshSet[n] = true
				}
			}
		}
		fresh := make([]string, 0, len(freshSet))
		for p := range freshSet {
			fresh = append(fresh, p)
		}
		rows, err := e.store.NotesMetaFor(ctx, id, fresh)
		if err != nil {
			return nil, err
		}
		for _, v := range rows {
			meta[v.Path] = v.Meta
		}
		next := []string{}
		for _, p := range pairs {
			if p.Source == p.Destination || !visible(meta[p.Source]) || !visible(meta[p.Destination]) {
				continue
			}
			for _, n := range []string{p.Source, p.Destination} {
				if !seen[n] {
					seen[n] = true
					keep = append(keep, n)
					next = append(next, n)
				}
			}
			edges[p] = true
		}
		frontier = next
	}
	if len(frontier) > 0 {
		pairs, err := e.store.LinkNeighbors(ctx, id, frontier)
		if err != nil {
			return nil, err
		}
		for _, p := range pairs {
			if p.Source != p.Destination && seen[p.Source] && seen[p.Destination] {
				edges[p] = true
			}
		}
	}
	tags, err := e.store.NoteTagsFor(ctx, id, keep)
	if err != nil {
		return nil, err
	}
	nodes := nodeTable{}
	index := map[string]uint32{}
	sort.Strings(keep)
	for _, path := range keep {
		m := meta[path]
		if m == nil {
			continue
		}
		typ := ""
		if m.OKFType != nil {
			typ = *m.OKFType
		}
		flags := uint8(0)
		if m.Reserved {
			flags = NodeReserved
		}
		index[path] = nodes.push(path, m.Title, flags, typ, serviceOf(path), tags[path])
	}
	type pair struct{ a, b uint32 }
	list := []pair{}
	for p := range edges {
		a, aok := index[p.Source]
		b, bok := index[p.Destination]
		if aok && bok {
			list = append(list, pair{a, b})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].a == list[j].a {
			return list[i].b < list[j].b
		}
		return list[i].a < list[j].a
	})
	flat := make([]uint32, 0, len(list)*2)
	for _, p := range list {
		flat = append(flat, p.a, p.b)
	}
	return finishGraph(nodes, flat, false, o.Orphans == nil || *o.Orphans), nil
}
