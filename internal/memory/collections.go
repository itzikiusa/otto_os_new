package memory

import (
	"context"
	"database/sql"
	"fmt"
	"otto/internal/core"
	"strings"
)

type GraphifyNode struct {
	ID      string  `json:"id"`
	Label   *string `json:"label"`
	Kind    *string `json:"kind"`
	Summary *string `json:"summary"`
	File    *string `json:"file"`
}
type GraphifyEdge struct {
	Source    string  `json:"source"`
	Target    string  `json:"target"`
	Rel       *string `json:"rel"`
	Certainty *string `json:"certainty"`
}
type GraphifyGraph struct {
	Nodes []GraphifyNode `json:"nodes"`
	Edges []GraphifyEdge `json:"edges"`
}
type ImportStats struct {
	Nodes uint64 `json:"nodes"`
	Edges uint64 `json:"edges"`
}
type GraphNode struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Kind       string `json:"kind"`
	Collection string `json:"collection"`
}
type GraphData struct {
	Nodes []GraphNode  `json:"nodes"`
	Edges []MemoryLink `json:"edges"`
}

func sourceLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i := range lines {
		if i < len(lines)-1 || strings.HasSuffix(content, "\n") {
			lines[i] = strings.TrimSuffix(lines[i], "\r")
		}
	}
	return lines
}
func ChunkText(collection, path, content string, window, overlap uint64) []NewMemory {
	lines := sourceLines(content)
	window = max(window, 1)
	step := uint64(1)
	if window > overlap {
		step = window - overlap
	}
	out := []NewMemory{}
	for start := uint64(0); start < uint64(len(lines)); {
		end := uint64(len(lines))
		if window < end-start {
			end = start + window
		}
		body := strings.Join(lines[start:end], "\n")
		if strings.TrimSpace(body) != "" {
			ref := fmt.Sprintf("%s#%d", path, start+1)
			confidence, salience := float32(.5), float32(.4)
			out = append(out, NewMemory{Collection: collection, RecordType: "chunk", Visibility: "shared", Scope: Workspace, Kind: "chunk", Title: fmt.Sprintf("%s:%d-%d", path, start+1, end), Body: body, Entities: []string{}, Tags: []string{}, SourceKind: "code", SourceRef: &ref, Refs: []MemoryRef{{Kind: "file", Ref: path}}, Confidence: &confidence, Salience: &salience})
		}
		if end >= uint64(len(lines)) {
			break
		}
		start += step
	}
	return out
}
func NodeToMemory(collection string, n GraphifyNode) NewMemory {
	title := n.ID
	if n.Label != nil {
		title = *n.Label
	}
	body := title
	if n.Summary != nil {
		body = *n.Summary
	}
	tags := []string{}
	if n.Kind != nil {
		tags = append(tags, *n.Kind)
	}
	refs := []MemoryRef{}
	if n.File != nil {
		refs = append(refs, MemoryRef{Kind: "file", Ref: *n.File})
	}
	confidence, salience := float32(.6), float32(.5)
	id := n.ID
	return NewMemory{Collection: collection, RecordType: "item", Visibility: "shared", Scope: Entity, Kind: "entity", Title: title, Body: body, Entities: []string{}, Tags: tags, SourceKind: "graphify", SourceRef: &id, Refs: refs, Confidence: &confidence, Salience: &salience}
}
func (s *Service) IngestText(ctx context.Context, ws, by, collection, path, content string) (uint64, error) {
	chunks := ChunkText(collection, path, content, 40, 8)
	n := uint64(len(chunks))
	_, e := s.Save(ctx, ws, by, chunks)
	if e != nil {
		return 0, e
	}
	return n, nil
}
func (s *Service) ImportGraph(ctx context.Context, ws, by, collection string, g GraphifyGraph) (ImportStats, error) {
	if s.remote != nil {
		return ImportStats{}, core.Error{Kind: core.Invalid, Detail: "graph import must run on the memory host"}
	}
	ids := map[string]string{}
	for _, n := range g.Nodes {
		saved, e := s.Save(ctx, ws, by, []NewMemory{NodeToMemory(collection, n)})
		if e != nil {
			return ImportStats{}, e
		}
		if len(saved) > 0 {
			ids[n.ID] = saved[0].ID
		}
	}
	var edges uint64
	for _, edge := range g.Edges {
		src, ok := ids[edge.Source]
		dst, ok2 := ids[edge.Target]
		if !ok || !ok2 {
			continue
		}
		rel := "relates_to"
		if edge.Rel != nil {
			rel = *edge.Rel
		}
		e := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, "INSERT OR REPLACE INTO memory_links(src_id,dst_id,rel,weight,certainty,created_at)VALUES(?,?,?,?,?,?)", src, dst, rel, 1.0, edge.Certainty, s.now().RFC3339())
			if e != nil {
				return dbError("memory.link", e)
			}
			return nil
		})
		if e != nil {
			return ImportStats{}, e
		}
		edges++
	}
	return ImportStats{Nodes: uint64(len(ids)), Edges: edges}, nil
}
func (s *Service) EntityGraphVisible(ctx context.Context, ws, id string, viewer *string) ([]MemoryLink, []Memory, error) {
	links, e := s.LinksVisible(ctx, ws, id, viewer)
	if e != nil {
		return nil, nil, e
	}
	neighbors := []Memory{}
	for _, l := range links {
		other := l.SrcID
		if other == id {
			other = l.DstID
		}
		if m, e := s.GetVisible(ctx, ws, other, viewer); e == nil {
			neighbors = append(neighbors, m)
		}
	}
	return links, neighbors, nil
}

// GraphVisible deliberately uses the local source repo even in remote mode.
func (s *Service) GraphVisible(ctx context.Context, ws string, collection, viewer *string) (GraphData, error) {
	query := "SELECT id,title,kind,collection FROM memories WHERE workspace_id=? AND active=1"
	args := []any{ws}
	if viewer != nil {
		query += " AND (visibility='shared' OR created_by=?)"
		args = append(args, *viewer)
	}
	if collection != nil {
		query += " AND collection=?"
		args = append(args, *collection)
	}
	query += " LIMIT 5000"
	rows, e := s.store.Reader.QueryContext(ctx, query, args...)
	if e != nil {
		return GraphData{}, dbError("memory.graph_nodes", e)
	}
	nodes := []GraphNode{}
	ids := map[string]bool{}
	for rows.Next() {
		var n GraphNode
		if e = rows.Scan(&n.ID, &n.Label, &n.Kind, &n.Collection); e != nil {
			rows.Close()
			return GraphData{}, dbError("memory.graph_nodes", e)
		}
		nodes = append(nodes, n)
		ids[n.ID] = true
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return GraphData{}, dbError("memory.graph_nodes", e)
	}
	links, e := s.localLinksVisible(ctx, ws, nil, viewer)
	if e != nil {
		return GraphData{}, e
	}
	edges := []MemoryLink{}
	for _, l := range links {
		if ids[l.SrcID] && ids[l.DstID] {
			edges = append(edges, l)
		}
	}
	return GraphData{Nodes: nodes, Edges: edges}, nil
}
