package dbviewer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func TestSchemaRootActualRedisWireFiltersHiddenKeyspaces(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	children := []string{"3"}
	_ = storePolicy(t, s.pool, policyFor(id, "bob", []string{"discover", "db_browse"}, &children))
	nodes := mustValue(s.SchemaRoot(context.Background(), id, "bob"))
	if len(nodes) != 1 || nodes[0].ID != "kdb:3" || nodes[0].Detail == nil || *nodes[0].Detail != "2 keys" {
		t.Fatal("hidden keyspace or count leaked", nodes)
	}
}
func TestBlankObjectSearchDoesNotResolveOrAuthorizeUnknownConnection(t *testing.T) {
	s, _, _, _ := resolutionFixture(t)
	result := mustValue(s.SearchObjects(context.Background(), "missing", "missing", model.ObjectSearchReq{Q: " \t"}))
	if !result.Supported || result.Hits == nil || len(result.Hits) != 0 || result.Scanned != 0 {
		t.Fatal(result)
	}
}

type objectMetadataFixture struct {
	*resolutionDriver
	detail model.ObjectDetail
	counts bool
	after  func()
}

func (d *objectMetadataFixture) ObjectDetailWithOpts(_ context.Context, _ model.Config, _ model.NodePath, counts bool) (model.ObjectDetail, error) {
	d.counts = counts
	if d.after != nil {
		d.after()
	}
	return d.detail, nil
}
func TestGovernedObjectDetailFiltersForeignTargetsDDLAndMongoValues(t *testing.T) {
	s, _, c, base := resolutionFixture(t)
	ctx := context.Background()
	children := []string{"app"}
	_ = storePolicy(t, s.pool, policyFor(c.ID, "bob", []string{"discover", "db_browse"}, &children))
	detail := model.NewObjectDetail("fixture", model.NodeCollection)
	detail.DDL = testPtr("CREATE TABLE fixture...")
	detail.ForeignKeys = []model.ForeignKey{{Name: "visible", RefSchema: testPtr("app")}, {Name: "hidden", RefSchema: testPtr("other")}, {Name: "implicit-visible"}}
	detail.Extra = map[string]any{"sampled_fields": map[string]any{"email": "string", "bad": map[string]any{"private": "fixture-value"}}, "sampled_paths": []any{"email", 42}, "sample": map[string]any{"private": "fixture-value"}, "stats": "fixture-value"}
	base.engine = model.Mongodb
	driver := &objectMetadataFixture{resolutionDriver: base, detail: detail}
	s.registry.drivers[model.Mongodb] = driver
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='mongodb' WHERE id=?`, c.ID)
	mustOK(t, e)
	result := mustValue(s.ObjectDetail(ctx, c.ID, "bob", "db:app/coll:fixture", true))
	if !driver.counts || len(result.ForeignKeys) != 2 || result.DDL != nil {
		t.Fatal("scoped metadata disclosure", result.ForeignKeys, result.DDL)
	}
	raw := mustValue(json.Marshal(result.Extra))
	if strings.Contains(string(raw), "fixture-value") || strings.Contains(string(raw), "stats") || string(raw) != `{"sampled_fields":{"email":"string"},"sampled_paths":["email"]}` {
		t.Fatal("Mongo extra disclosure", string(raw))
	}
	driver.after = func() { _, e := s.pool.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='bob'`); mustOK(t, e) }
	_, e = s.ObjectDetail(ctx, c.ID, "bob", "db:app/coll:fixture", false)
	assertErrorKind(t, e, core.Forbidden, "account disabled")
}
