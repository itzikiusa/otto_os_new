package postgres

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestNativeAuthenticationProbeAndSourceCapabilities(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT version()" {
			return fixtureRows([]string{"version"}, []uint32{pgtype.TextOID}, []any{"PostgreSQL private fixture 16"})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	result, err := driver.Test(ctx, cfg)
	if err != nil || !result.OK || result.ServerVersion == nil || *result.ServerVersion != "PostgreSQL private fixture 16" || result.LatencyMS == nil {
		t.Fatalf("probe: %+v %v", result, err)
	}
	cap := driver.Capabilities()
	if cap.Engine != model.Postgres || !cap.SQL || !cap.Joins || !cap.MultiStatement || !cap.Cancel || !cap.Explain || cap.Transactions || cap.DefaultPort != 5432 {
		t.Fatalf("capabilities: %+v", cap)
	}
	bad := cfg
	bad.Password = ptr("wrong-private-fixture-password")
	bad.Params = map[string]json.RawMessage{"separate-fixture": json.RawMessage(`true`)}
	result, err = driver.Test(ctx, bad)
	if err != nil || result.OK || result.LatencyMS != nil || !strings.Contains(result.Message, "authentication rejected") {
		t.Fatalf("source failed TestResult shape: %+v %v", result, err)
	}
}

func TestSchemaRootOrdersPublicAndLazyFolderCatalogs(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if strings.Contains(req.SQL, "ORDER BY (nspname <> 'public'), nspname") {
			return fixtureRows([]string{"nspname"}, []uint32{pgtype.TextOID}, []any{"public"}, []any{"shop"})
		}
		if strings.Contains(req.SQL, "pg_matviews") {
			return fixtureRows([]string{"count"}, []uint32{pgtype.Int8OID}, []any{int64(2)})
		}
		if strings.Contains(req.SQL, "pg_proc") && strings.Contains(req.SQL, "count(*)") {
			return fixtureRows([]string{"count"}, []uint32{pgtype.Int8OID}, []any{int64(1)})
		}
		if strings.Contains(req.SQL, "c.relkind IN ('r','p')") {
			if len(req.Params) != 2 || string(req.Params[0]) != "shop" || string(req.Params[1]) != "%ord%" {
				t.Errorf("scope/filter not bound: %+v", req)
			}
			return fixtureRows([]string{"relname"}, []uint32{pgtype.TextOID}, []any{"orders"})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	root, err := driver.SchemaRoot(ctx, cfg)
	if err != nil || len(root) != 2 || root[0].ID != "db:public" || root[0].Kind != model.NodeSchema || !root[0].HasChildren {
		t.Fatalf("root %+v %v", root, err)
	}
	folders, err := driver.SchemaChildren(ctx, cfg, model.ParseNodePath("db:shop"), nil)
	if err != nil || len(folders) != 4 || folders[2].ID != "db:shop/folder:matviews" || folders[2].Detail == nil || *folders[2].Detail != "2" {
		t.Fatalf("folders %+v %v", folders, err)
	}
	tables, err := driver.SchemaChildren(ctx, cfg, model.ParseNodePath("db:shop/folder:tables"), ptr("ord"))
	if err != nil || len(tables) != 1 || tables[0].ID != "db:shop/table:orders" || !tables[0].HasChildren {
		t.Fatalf("tables %+v %v", tables, err)
	}
}
