package postgres

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestObjectDetailSynthesizesQuotedDDLCompositeIndexesAndForeignKeys(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		sql := req.SQL
		switch {
		case strings.Contains(sql, "a.attname AS name"):
			return fixtureRows([]string{"name", "data_type", "nullable", "col_default"}, []uint32{pgtype.TextOID, pgtype.TextOID, pgtype.BoolOID, pgtype.TextOID}, []any{"id", "bigint", false, nil}, []any{"total", "numeric(20,4)", true, "0"})
		case strings.Contains(sql, "con.contype = 'p'"):
			return fixtureRows([]string{"attname"}, []uint32{pgtype.TextOID}, []any{"id"})
		case strings.Contains(sql, "ic.relname AS name"):
			return fixtureRows([]string{"name", "is_unique", "method", "def", "col", "ord"}, []uint32{pgtype.TextOID, pgtype.BoolOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.Int4OID}, []any{"idx_total", false, "btree", "CREATE INDEX idx_total ON shop.orders USING btree (total, id)", "total", int32(1)}, []any{"idx_total", false, "btree", "CREATE INDEX idx_total ON shop.orders USING btree (total, id)", "id", int32(2)})
		case strings.Contains(sql, "con.conname AS name"):
			return fixtureRows([]string{"name", "col", "ref_schema", "ref_table", "ref_col", "ord"}, []uint32{pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.Int4OID}, []any{"fk_total", "total", "other", "totals", "id", int32(1)})
		case strings.Contains(sql, "pg_get_constraintdef"):
			return fixtureRows([]string{"conname", "def"}, []uint32{pgtype.TextOID, pgtype.TextOID}, []any{"orders_pkey", "PRIMARY KEY (id)"})
		case strings.Contains(sql, "AND NOT ix.indisprimary"):
			return fixtureRows([]string{"def"}, []uint32{pgtype.TextOID}, []any{"CREATE INDEX idx_total ON shop.orders USING btree (total, id)"})
		case strings.Contains(sql, "c.reltuples"):
			return fixtureRows([]string{"reltuples"}, []uint32{pgtype.Float8OID}, []any{12.9})
		default:
			return unsupportedFixture(req)
		}
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	detail, err := driver.ObjectDetailWithOpts(ctx, cfg, model.ParseNodePath("db:shop/table:orders"), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Columns) != 2 || detail.Columns[0].Key == nil || *detail.Columns[0].Key != "PRI" || len(detail.Indexes) != 1 || len(detail.Indexes[0].Columns) != 2 || len(detail.ForeignKeys) != 1 || detail.ForeignKeys[0].RefSchema == nil || *detail.ForeignKeys[0].RefSchema != "other" || detail.RowCount == nil || *detail.RowCount != 12 {
		t.Fatalf("detail %+v", detail)
	}
	want := "CREATE TABLE \"shop\".\"orders\" (\n    \"id\" bigint NOT NULL,\n    \"total\" numeric(20,4) DEFAULT 0,\n    CONSTRAINT \"orders_pkey\" PRIMARY KEY (id)\n);\nCREATE INDEX idx_total ON shop.orders USING btree (total, id);"
	if detail.DDL == nil || *detail.DDL != want {
		t.Fatalf("DDL got %v want %q", detail.DDL, want)
	}
}

func TestSearchPreservesSourceLimitBeforeKindFilteringAndSchemaCount(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if strings.Contains(req.SQL, "c.relname ILIKE $1") {
			if !strings.Contains(req.SQL, "n.nspname = $3") || len(req.Params) != 3 || string(req.Params[0]) != "%ord%" || string(req.Params[2]) != "shop" {
				t.Errorf("search binds changed: %+v", req)
			}
			return fixtureRows([]string{"nspname", "relname", "relkind"}, []uint32{pgtype.TextOID, pgtype.TextOID, pgtype.TextOID}, []any{"shop", "orders_view", "v"}, []any{"shop", "orders", "r"})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	found, err := driver.SearchObjects(ctx, cfg, model.ObjectSearchReq{Q: "ord", Schema: ptr("shop"), Kinds: []string{"table"}, Limit: 1})
	if err != nil || !found.Supported || !found.Truncated || len(found.Hits) != 0 || found.Scanned != 0 {
		t.Fatalf("source prefilter clipping changed: %+v %v", found, err)
	}
}

func TestBulkSchemaGraphMakesSetBasedReadsAndPreservesCompositeEdgesAtCap(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		sql := req.SQL
		if strings.Contains(sql, "con.contype::text") {
			return fixtureRows([]string{"table", "name", "kind", "column", "ref_schema", "ref_table", "ref_col"}, []uint32{pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID}, []any{"a", "pk_a", "p", "id", nil, nil, nil}, []any{"b", "fk_ab", "f", "a1", nil, "a", "id"}, []any{"b", "fk_ab", "f", "a2", nil, "a", "id2"})
		}
		if strings.Contains(sql, "a.attname,") {
			return fixtureRows([]string{"table", "column", "type", "nullable"}, []uint32{pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.BoolOID}, []any{"a", "id", "int", false}, []any{"b", "a1", "int", false}, []any{"b", "a2", "int", false})
		}
		if strings.Contains(sql, "c.relname, c.relkind::text") {
			return fixtureRows([]string{"table", "kind"}, []uint32{pgtype.TextOID, pgtype.TextOID}, []any{"a", "r"}, []any{"b", "r"}, []any{"v", "v"})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	graph, err := driver.SchemaGraphBulk(ctx, cfg, "s", 2)
	if err != nil || graph == nil || !graph.Truncated || !graph.Relationships || len(graph.Tables) != 2 || !graph.Tables[0].Columns[0].PrimaryKey || !graph.Tables[1].Columns[0].ForeignKey || len(graph.Edges) != 1 || len(graph.Edges[0].FromColumns) != 2 || graph.Edges[0].ToSchema != "s" {
		t.Fatalf("graph %+v %v", graph, err)
	}
	if got := len(f.seen()); got != 3 {
		t.Fatalf("bulk graph issued %dqueries instead of3", got)
	}
}
