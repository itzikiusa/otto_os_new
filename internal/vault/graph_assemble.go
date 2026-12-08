package vault

import (
	"otto/internal/core"
	"sort"
	"strings"
)

type nodeTable struct {
	paths, titles   []string
	flags           []uint8
	types, services []string
	tags            [][]string
}

func (n *nodeTable) push(path, title string, flags uint8, typ, service string, tags []string) uint32 {
	i := uint32(len(n.paths))
	n.paths = append(n.paths, path)
	n.titles = append(n.titles, title)
	n.flags = append(n.flags, flags)
	n.types = append(n.types, typ)
	n.services = append(n.services, service)
	n.tags = append(n.tags, tags)
	return i
}
func (n *nodeTable) retain(keep map[uint32]bool) map[uint32]uint32 {
	remap := map[uint32]uint32{}
	out := nodeTable{}
	for i, path := range n.paths {
		if keep[uint32(i)] {
			j := out.push(path, n.titles[i], n.flags[i], n.types[i], n.services[i], n.tags[i])
			remap[uint32(i)] = j
		}
	}
	*n = out
	return remap
}
func intern(values []string) ([]uint16, []string) {
	ix := map[string]uint16{}
	labels := []string{}
	ids := make([]uint16, len(values))
	for i, v := range values {
		id, ok := ix[v]
		if !ok {
			id = uint16(len(labels))
			ix[v] = id
			labels = append(labels, v)
		}
		ids[i] = id
	}
	return ids, labels
}
func internTypes(values []string) ([]uint16, []string) {
	ix := map[string]uint16{}
	casings := []map[string]int{}
	ids := make([]uint16, len(values))
	for i, v := range values {
		display := strings.TrimSpace(v)
		if display == "" {
			display = TypeUntyped
		}
		lower := sourceLower(display)
		id, ok := ix[lower]
		if !ok {
			id = uint16(len(casings))
			ix[lower] = id
			casings = append(casings, map[string]int{})
		}
		casings[id][display]++
		ids[i] = id
	}
	labels := make([]string, len(casings))
	for i, cases := range casings {
		best, n := "", -1
		for value, count := range cases {
			if count > n || count == n && value < best {
				best = value
				n = count
			}
		}
		labels[i] = best
	}
	return ids, labels
}
func internTags(tags [][]string) ([]uint32, []uint16, []string) {
	ix := map[string]uint16{}
	labels := []string{}
	ids := []uint16{}
	offsets := []uint32{0}
	for _, values := range tags {
		for _, v := range values {
			id, ok := ix[v]
			if !ok {
				id = uint16(len(labels))
				ix[v] = id
				labels = append(labels, v)
			}
			ids = append(ids, id)
		}
		offsets = append(offsets, uint32(len(ids)))
	}
	return offsets, ids, labels
}
func finishGraph(nodes nodeTable, edges []uint32, truncated, orphans bool) *GraphPayload {
	if !orphans {
		keep := map[uint32]bool{}
		for _, i := range edges {
			keep[i] = true
		}
		remap := nodes.retain(keep)
		for i, old := range edges {
			edges[i] = remap[old]
		}
	}
	types, typeLabels := internTypes(nodes.types)
	services, serviceLabels := intern(nodes.services)
	off, tags, tagLabels := internTags(nodes.tags)
	return &GraphPayload{Paths: nonnil(nodes.paths), Titles: nonnil(nodes.titles), Flags: nonnil(nodes.flags), Types: types, TypeLabels: typeLabels, Services: services, ServiceLabels: serviceLabels, TagOff: off, TagIDs: tags, TagLabels: tagLabels, Edges: nonnil(edges), Truncated: truncated}
}
func serviceOf(path string) string {
	if dir, _, ok := strings.Cut(path, "/"); ok {
		return dir
	}
	return ServiceRoot
}
func assembleGraph(notes []NoteSummary, rawEdges []EdgeRow, tagRows []NoteTag, ghosts []LinkPair, o GraphOpts) (*GraphPayload, error) {
	orphans := o.Orphans == nil || *o.Orphans
	perNote := map[string][]string{}
	for _, t := range tagRows {
		perNote[t.Path] = append(perNote[t.Path], t.Tag)
	}
	index := map[string]uint32{}
	nodes := nodeTable{}
	for _, note := range notes {
		if note.Reserved && !o.Reserved {
			continue
		}
		typ := ""
		if note.OKFType != nil {
			typ = *note.OKFType
		}
		flags := uint8(0)
		if note.Reserved {
			flags = NodeReserved
		}
		i := nodes.push(note.Path, note.Title, flags, typ, serviceOf(note.Path), perNote[note.Path])
		delete(perNote, note.Path)
		index[note.Path] = i
	}
	type edge struct{ a, b uint32 }
	edges := []edge{}
	for _, e := range rawEdges {
		a, aok := index[e.Source]
		b, bok := index[e.Destination]
		if aok && bok && a != b {
			edges = append(edges, edge{a, b})
		}
	}
	if o.Ghosts {
		ghostIndex := map[string]uint32{}
		for _, g := range ghosts {
			source, ok := index[g.Source]
			if !ok {
				continue
			}
			key := sourceLower(strings.TrimSpace(g.Destination))
			id, ok := ghostIndex[key]
			if !ok {
				id = nodes.push("ghost:"+g.Destination, g.Destination, NodeGhost, TypeGhost, ServiceGhost, nil)
				ghostIndex[key] = id
			}
			edges = append(edges, edge{source, id})
		}
	}
	if o.Tags {
		tagIndex := map[string]uint32{}
		for _, tag := range tagRows {
			source, ok := index[tag.Path]
			if !ok {
				continue
			}
			id, ok := tagIndex[tag.Tag]
			if !ok {
				id = nodes.push("tag:"+tag.Tag, "#"+tag.Tag, NodeTag, TypeTag, ServiceTags, nil)
				tagIndex[tag.Tag] = id
			}
			edges = append(edges, edge{source, id})
		}
	}
	if o.Mode == "local" {
		if o.Path == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "local graph requires `path`"}
		}
		focus, err := checkRel(*o.Path)
		if err != nil {
			return nil, err
		}
		fi, ok := index[focus]
		if !ok {
			return nil, core.Error{Kind: core.NotFound, Detail: "note " + focus}
		}
		depth := min(max(o.Depth, 1), 3)
		adj := map[uint32][]uint32{}
		for _, e := range edges {
			adj[e.a] = append(adj[e.a], e.b)
			adj[e.b] = append(adj[e.b], e.a)
		}
		keep := map[uint32]bool{fi: true}
		frontier := []uint32{fi}
		for d := uint64(0); d < depth; d++ {
			next := []uint32{}
			for _, n := range frontier {
				for _, m := range adj[n] {
					if !keep[m] {
						keep[m] = true
						next = append(next, m)
					}
				}
			}
			frontier = next
		}
		remap := nodes.retain(keep)
		flat := []uint32{}
		for _, e := range edges {
			if keep[e.a] && keep[e.b] {
				flat = append(flat, remap[e.a], remap[e.b])
			}
		}
		return finishGraph(nodes, flat, false, orphans), nil
	}
	budget := o.EdgeBudget
	if budget == 0 {
		budget = 2_000_000
	}
	truncated := uint64(len(edges)) > budget
	if truncated {
		degree := make([]uint32, len(nodes.paths))
		for _, e := range edges {
			degree[e.a]++
			degree[e.b]++
		}
		sort.SliceStable(edges, func(i, j int) bool {
			a, b := edges[i], edges[j]
			return degree[a.a]+degree[a.b] > degree[b.a]+degree[b.b]
		})
		edges = edges[:int(budget)]
	}
	flat := make([]uint32, 0, len(edges)*2)
	for _, e := range edges {
		flat = append(flat, e.a, e.b)
	}
	return finishGraph(nodes, flat, truncated, orphans), nil
}
