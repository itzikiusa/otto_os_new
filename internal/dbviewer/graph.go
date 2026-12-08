package dbviewer

import (
	"context"
	"fmt"
	"sync"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func (s *Service) SchemaGraph(ctx context.Context, id, user, schema string, maxTables int) (model.SchemaGraph, error) {
	if maxTables < 0 {
		return model.SchemaGraph{}, core.Error{Kind: core.Invalid, Detail: "max_tables cannot be negative"}
	}
	r, e := s.resolve(ctx, id, user, accessChild(&schema), "db_browse", false)
	if e != nil {
		return model.SchemaGraph{}, e
	}
	defer r.release()
	relationships := r.driver.Capabilities().Joins
	if r.config.Engine == model.Redis {
		return model.SchemaGraph{Schema: schema, Tables: []model.GraphTable{}, Edges: []model.GraphEdge{}}, nil
	}
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%d", id, r.config.CacheKey(), schema, maxTables)
	graph, e := s.graphs.getOrBuild(ctx, key, func(run context.Context) (model.SchemaGraph, error) {
		return s.buildSchemaGraph(run, r, schema, maxTables)
	})
	if e != nil {
		return model.SchemaGraph{}, e
	}
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return model.SchemaGraph{}, e
	}
	targets := make([]string, len(graph.Edges))
	for i, edge := range graph.Edges {
		targets[i] = edge.ToSchema
	}
	allowed, e := s.authorizeNodes(ctx, snap, user, targets, "db_browse")
	if e != nil {
		return model.SchemaGraph{}, e
	}
	out := cloneGraph(graph)
	out.Edges = []model.GraphEdge{}
	for i, edge := range graph.Edges {
		if allowed[i] {
			copy := edge
			copy.FromColumns = append([]string{}, edge.FromColumns...)
			copy.ToColumns = append([]string{}, edge.ToColumns...)
			out.Edges = append(out.Edges, copy)
		}
	}
	out.Relationships = graph.Relationships && relationships
	if e = s.authorizeSnapshot(ctx, snap, user, &schema, "db_browse"); e != nil {
		return model.SchemaGraph{}, e
	}
	return out, nil
}
func (s *Service) buildSchemaGraph(ctx context.Context, r *resolved, schema string, maxTables int) (model.SchemaGraph, error) {
	graph, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) (*model.SchemaGraph, error) {
		return r.driver.SchemaGraphBulk(run, r.config, schema, maxTables)
	})
	if e == nil && graph != nil {
		return *graph, nil
	}
	if e != nil {
		if stopped := r.config.Check(); stopped != nil {
			return model.SchemaGraph{}, stopped
		}
	}
	nodes, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) ([]model.SchemaNode, error) {
		return r.driver.SchemaChildren(run, r.config, model.ParseNodePath("db:"+schema), nil)
	})
	if e != nil {
		return model.SchemaGraph{}, e
	}
	objects := []model.SchemaNode{}
	total := 0
	add := func(node model.SchemaNode) {
		if node.Kind != model.NodeTable && node.Kind != model.NodeView && node.Kind != model.NodeCollection {
			return
		}
		total++
		if len(objects) < maxTables {
			objects = append(objects, node)
		}
	}
	for _, node := range nodes {
		if node.Kind == model.NodeFolder {
			children, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) ([]model.SchemaNode, error) {
				return r.driver.SchemaChildren(run, r.config, model.ParseNodePath(node.ID), nil)
			})
			if e != nil {
				return model.SchemaGraph{}, e
			}
			for _, child := range children {
				add(child)
			}
		} else {
			add(node)
		}
	}
	type detailed struct {
		node   model.SchemaNode
		detail model.ObjectDetail
		err    error
	}
	jobs := make(chan model.SchemaNode, len(objects))
	results := make(chan detailed, len(objects))
	for _, node := range objects {
		jobs <- node
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(8, len(objects)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for node := range jobs {
				detail, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) (model.ObjectDetail, error) {
					return r.driver.ObjectDetail(run, r.config, model.ParseNodePath(node.ID))
				})
				results <- detailed{node, detail, e}
			}
		}()
	}
	workers.Wait()
	close(results)
	if e = r.config.Check(); e != nil {
		return model.SchemaGraph{}, e
	}
	out := model.SchemaGraph{Schema: schema, Tables: []model.GraphTable{}, Edges: []model.GraphEdge{}, Relationships: r.driver.Capabilities().Joins, Truncated: total > len(objects)}
	for result := range results {
		if result.err != nil {
			continue
		}
		detail := result.detail
		pk, fk := map[string]bool{}, map[string]bool{}
		for _, name := range detail.PrimaryKey {
			pk[name] = true
		}
		for _, key := range detail.ForeignKeys {
			for _, name := range key.Columns {
				fk[name] = true
			}
		}
		columns := make([]model.GraphColumn, len(detail.Columns))
		for i, column := range detail.Columns {
			columns[i] = model.GraphColumn{Name: column.Name, DataType: column.DataType, Nullable: column.Nullable, PrimaryKey: pk[column.Name], ForeignKey: fk[column.Name]}
		}
		for _, key := range detail.ForeignKeys {
			target := schema
			if key.RefSchema != nil {
				target = *key.RefSchema
			}
			out.Edges = append(out.Edges, model.GraphEdge{Name: key.Name, FromTable: detail.Name, FromColumns: append([]string{}, key.Columns...), ToSchema: target, ToTable: key.RefTable, ToColumns: append([]string{}, key.RefColumns...)})
		}
		out.Tables = append(out.Tables, model.GraphTable{ID: result.node.ID, Schema: schema, Name: detail.Name, Kind: detail.Kind, Columns: columns})
	}
	return out, nil
}
