package dbviewer

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"otto/internal/dbdrivers/model"
)

type graphFixtureDriver struct {
	*resolutionDriver
	bulkCalls atomic.Int32
	bulk      *model.SchemaGraph
	bulkErr   error
	children  map[string][]model.SchemaNode
	details   map[string]model.ObjectDetail
	afterBulk func()
}

func (d *graphFixtureDriver) Capabilities() model.Capabilities {
	return model.Capabilities{Joins: true}
}
func (d *graphFixtureDriver) SchemaGraphBulk(_ context.Context, _ model.Config, _ string, _ int) (*model.SchemaGraph, error) {
	d.bulkCalls.Add(1)
	if d.afterBulk != nil {
		d.afterBulk()
	}
	return d.bulk, d.bulkErr
}
func (d *graphFixtureDriver) SchemaChildren(_ context.Context, _ model.Config, path model.NodePath, _ *string) ([]model.SchemaNode, error) {
	return d.children[path.ID()], nil
}
func (d *graphFixtureDriver) ObjectDetail(_ context.Context, _ model.Config, path model.NodePath) (model.ObjectDetail, error) {
	if value, ok := d.details[path.ID()]; ok {
		return value, nil
	}
	return model.ObjectDetail{}, errors.New("fixture dropped table")
}
func graphFixture(t *testing.T) (*Service, string, *graphFixtureDriver) {
	t.Helper()
	s, _, c, base := resolutionFixture(t)
	base.engine = model.Postgres
	driver := &graphFixtureDriver{resolutionDriver: base}
	s.registry.drivers[model.Postgres] = driver
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='postgres' WHERE id=?`, c.ID)
	mustOK(t, e)
	return s, c.ID, driver
}
func TestSchemaGraphRedisReturnsSourceEmptyWithoutNativeTree(t *testing.T) {
	s, id, peer := queryFixture(t, false)
	graph := mustValue(s.SchemaGraph(context.Background(), id, "alice", "3", 60))
	if graph.Schema != "3" || graph.Relationships || graph.Tables == nil || graph.Edges == nil || len(graph.Tables) != 0 {
		t.Fatal(graph)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.commands) != 0 {
		t.Fatal("Redis diagram attempted db-rooted native tree")
	}
}
func TestSchemaGraphBulkCacheCopiesAndFiltersEdgesPerCurrentCaller(t *testing.T) {
	s, id, driver := graphFixture(t)
	ctx := context.Background()
	children := []string{"app"}
	_ = storePolicy(t, s.pool, policyFor(id, "bob", []string{"discover", "db_browse"}, &children))
	driver.bulk = &model.SchemaGraph{Schema: "app", Tables: []model.GraphTable{{ID: "db:app/table:t", Schema: "app", Name: "t", Columns: []model.GraphColumn{{Name: "id", PrimaryKey: true}}}}, Edges: []model.GraphEdge{{Name: "visible", ToSchema: "app"}, {Name: "hidden", ToSchema: "other"}}, Relationships: true}
	graph := mustValue(s.SchemaGraph(ctx, id, "bob", "app", 60))
	if len(graph.Edges) != 1 || graph.Edges[0].Name != "visible" || !graph.Relationships {
		t.Fatal("hidden relationship leaked", graph)
	}
	graph.Tables[0].Columns[0].Name = "changed"
	graph.Edges[0].Name = "changed"
	again := mustValue(s.SchemaGraph(ctx, id, "bob", "app", 60))
	if again.Tables[0].Columns[0].Name != "id" || again.Edges[0].Name != "visible" || driver.bulkCalls.Load() != 1 {
		t.Fatal("graph cache copy/single build", again, driver.bulkCalls.Load())
	}
	driver.afterBulk = func() { _, e := s.pool.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='bob'`); mustOK(t, e) }
	// A different cap forces another build and the fresh post-build gate rejects.
	if _, e := s.SchemaGraph(ctx, id, "bob", "app", 61); e == nil {
		t.Fatal("metadata returned after disabled-account change")
	}
}
func TestSchemaGraphFallbackSkipsRoutinesFailedDetailsAndMarksTruncation(t *testing.T) {
	s, id, d := graphFixture(t)
	d.bulkErr = errors.New("fixture catalog denied")
	d.children = map[string][]model.SchemaNode{"db:app": {model.NewSchemaNode("db:app/folder:tables", "Tables", model.NodeFolder)}, "db:app/folder:tables": {model.NewSchemaNode("db:app/table:a", "a", model.NodeTable), model.NewSchemaNode("db:app/proc:p", "p", model.NodeProcedure), model.NewSchemaNode("db:app/table:dropped", "dropped", model.NodeTable), model.NewSchemaNode("db:app/table:b", "b", model.NodeTable)}}
	detail := model.NewObjectDetail("a", model.NodeTable)
	detail.Columns = []model.ColumnDef{{Name: "id", DataType: "int"}, {Name: "parent", DataType: "int", Nullable: true}}
	detail.PrimaryKey = []string{"id"}
	detail.ForeignKeys = []model.ForeignKey{{Name: "self", Columns: []string{"parent"}, RefTable: "a", RefColumns: []string{"id"}}}
	d.details = map[string]model.ObjectDetail{"db:app/table:a": detail}
	graph := mustValue(s.SchemaGraph(context.Background(), id, "alice", "app", 2))
	if !graph.Truncated || len(graph.Tables) != 1 || graph.Tables[0].Name != "a" || !graph.Tables[0].Columns[0].PrimaryKey || !graph.Tables[0].Columns[1].ForeignKey || len(graph.Edges) != 1 || graph.Edges[0].ToSchema != "app" {
		t.Fatal(fmt.Sprintf("fallback projection: %+v", graph))
	}
}
