// Package graph projects the full Vault graph from ordered, resolved index rows.
// The caller owns filesystem access, SQLite, local graph traversal and caching.
package graph

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

const defaultEdgeBudget = 2_000_000

type Note struct {
	Path     string `json:"path"`
	Title    string `json:"title"`
	Type     string `json:"type"`
	Reserved bool   `json:"reserved"`
}

type Edge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type NoteTag struct {
	Path string `json:"path"`
	Tag  string `json:"tag"`
}

type Options struct {
	Mode       string `json:"mode"`
	Tags       bool   `json:"tags"`
	Orphans    *bool  `json:"orphans"`
	Reserved   bool   `json:"reserved"`
	Ghosts     bool   `json:"ghosts"`
	EdgeBudget uint64 `json:"edge_budget"`
}

type Input struct {
	Notes   []Note    `json:"notes"`
	Edges   []Edge    `json:"edges"`
	Tags    []NoteTag `json:"tags"`
	Ghosts  []Edge    `json:"ghosts"`
	Options Options   `json:"options"`
}

type Payload struct {
	Paths         []string `json:"paths"`
	Titles        []string `json:"titles"`
	Types         []uint16 `json:"types"`
	TypeLabels    []string `json:"type_labels"`
	Services      []uint16 `json:"services"`
	ServiceLabels []string `json:"service_labels"`
	TagOffsets    []uint32 `json:"tag_off"`
	TagIDs        []uint16 `json:"tag_ids"`
	TagLabels     []string `json:"tag_labels"`
	// A []byte would marshal as base64. The Vault wire contract uses numbers.
	Flags      []uint16 `json:"flags"`
	Edges      []uint32 `json:"edges"`
	Truncated  bool     `json:"truncated"`
	TotalEdges uint64   `json:"total_edges,omitzero"`
}

const (
	nodeGhost uint8 = 1 << iota
	nodeTag
	nodeReserved
)

type node struct {
	path     string
	title    string
	noteType string
	service  string
	tags     []string
	flags    uint8
}

type nodePair struct {
	source uint32
	target uint32
}

type noteIDs struct {
	first uint32
	last  uint32
}

type rowView[T any] struct {
	count       int
	rows        []T
	fromColumns func(int) T
}

func existingRows[T any](rows []T) rowView[T] {
	return rowView[T]{count: len(rows), rows: rows}
}

func (r rowView[T]) at(index int) T {
	if r.fromColumns != nil {
		return r.fromColumns(index)
	}
	return r.rows[index]
}

type projectionRows struct {
	notes  rowView[Note]
	edges  rowView[Edge]
	tags   rowView[NoteTag]
	ghosts rowView[Edge]
}

// Project applies the full graph's orphan, tag, ghost, reserved and edge budget
// options. Input order determines node IDs and breaks equal-degree budget ties.
func Project(input Input) (Payload, error) {
	return project(projectionRows{
		notes: existingRows(input.Notes), edges: existingRows(input.Edges),
		tags: existingRows(input.Tags), ghosts: existingRows(input.Ghosts),
	}, input.Options)
}

func project(input projectionRows, options Options) (Payload, error) {
	if options.Mode == "local" {
		return Payload{}, errors.New("local graph requires the host index")
	}

	nodes := make([]node, 0, input.notes.count)
	addNode := func(item node) uint32 {
		id := uint32(len(nodes))
		nodes = append(nodes, item)
		return id
	}
	noteIndex := make(map[string]noteIDs, input.notes.count)
	for i := range input.notes.count {
		row := input.notes.at(i)
		if row.Reserved && !options.Reserved {
			continue
		}
		service, _, nested := strings.Cut(row.Path, "/")
		if !nested {
			service = "/"
		}
		item := node{path: row.Path, title: row.Title, noteType: row.Type, service: service}
		if row.Reserved {
			item.flags = nodeReserved
		}
		id := addNode(item)
		ids, duplicate := noteIndex[row.Path]
		if !duplicate {
			ids.first = id
		}
		ids.last = id
		noteIndex[row.Path] = ids
	}

	edgeCapacity := input.edges.count
	if options.Ghosts {
		edgeCapacity += input.ghosts.count
	}
	if options.Tags {
		edgeCapacity += input.tags.count
	}
	edges := make([]nodePair, 0, edgeCapacity)
	for i := range input.edges.count {
		row := input.edges.at(i)
		from, hasSource := noteIndex[row.Source]
		to, hasTarget := noteIndex[row.Target]
		if hasSource && hasTarget && from.last != to.last {
			edges = append(edges, nodePair{from.last, to.last})
		}
	}
	if options.Ghosts {
		ghostIDs := make(map[string]uint32)
		for i := range input.ghosts.count {
			row := input.ghosts.at(i)
			from, exists := noteIndex[row.Source]
			if !exists {
				continue
			}
			key := lower(strings.TrimSpace(row.Target))
			to, seen := ghostIDs[key]
			if !seen {
				to = addNode(node{path: "ghost:" + row.Target, title: row.Target, noteType: "unresolved", service: "unresolved", flags: nodeGhost})
				ghostIDs[key] = to
			}
			edges = append(edges, nodePair{from.last, to})
		}
	}
	tagIDs := make(map[string]uint32)
	for i := range input.tags.count {
		row := input.tags.at(i)
		from, exists := noteIndex[row.Path]
		if !exists {
			continue
		}
		// The first eligible occurrence owns tag metadata. Links resolve to
		// the last occurrence, including when a legacy fixture repeats a path.
		nodes[from.first].tags = append(nodes[from.first].tags, row.Tag)
		if !options.Tags {
			continue
		}
		to, seen := tagIDs[row.Tag]
		if !seen {
			to = addNode(node{path: "tag:" + row.Tag, title: "#" + row.Tag, noteType: "tag", service: "tags", flags: nodeTag})
			tagIDs[row.Tag] = to
		}
		edges = append(edges, nodePair{from.last, to})
	}

	budget := options.EdgeBudget
	if budget == 0 {
		budget = defaultEdgeBudget
	}
	truncated := uint64(len(edges)) > budget
	total := uint64(0)
	if truncated {
		total = uint64(len(edges))
		degrees := make([]uint32, len(nodes))
		for _, edge := range edges {
			degrees[edge.source]++
			degrees[edge.target]++
		}
		keepTopEdges(edges, int(budget), degrees)
		edges = edges[:budget]
	}
	if options.Orphans != nil && !*options.Orphans {
		nodes, edges = pruneOrphans(nodes, edges)
	}
	result := compact(nodes, edges)
	result.Truncated = truncated
	result.TotalEdges = total
	return result, nil
}

// keepTopEdges partitions by degree, source and target. Equal pairs are
// interchangeable. The sort fallback bounds adversarial pivot sequences.
func keepTopEdges(edges []nodePair, take int, degrees []uint32) {
	order := func(a, b nodePair) int {
		byDegree := cmp.Compare(degrees[b.source]+degrees[b.target], degrees[a.source]+degrees[a.target])
		if byDegree != 0 {
			return byDegree
		}
		if a.source != b.source {
			return cmp.Compare(a.source, b.source)
		}
		return cmp.Compare(a.target, b.target)
	}
	work := uint64(len(edges)) * 4
	for take > 0 && take < len(edges) {
		if work < uint64(len(edges)) {
			slices.SortFunc(edges, order)
			return
		}
		work -= uint64(len(edges))
		pivot := edges[len(edges)/2]
		firstEqual, firstAfter := 0, len(edges)
		for i := 0; i < firstAfter; {
			switch order(edges[i], pivot) {
			case -1:
				edges[firstEqual], edges[i] = edges[i], edges[firstEqual]
				firstEqual++
				i++
			case 0:
				i++
			default:
				firstAfter--
				edges[i], edges[firstAfter] = edges[firstAfter], edges[i]
			}
		}
		switch {
		case take < firstEqual:
			edges = edges[:firstEqual]
		case take > firstAfter:
			take -= firstAfter
			edges = edges[firstAfter:]
		default:
			return
		}
	}
}

func pruneOrphans(nodes []node, edges []nodePair) ([]node, []nodePair) {
	connected := make([]bool, len(nodes))
	for _, edge := range edges {
		connected[edge.source], connected[edge.target] = true, true
	}
	remap := make([]uint32, len(nodes))
	kept := nodes[:0]
	for id, item := range nodes {
		if connected[id] {
			remap[id] = uint32(len(kept))
			kept = append(kept, item)
		}
	}
	for i, edge := range edges {
		edges[i] = nodePair{remap[edge.source], remap[edge.target]}
	}
	return kept, edges
}
