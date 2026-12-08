package mysql

import (
	"context"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"io"
	"net"
	"strings"
	"testing"
)

func mysqlTextRows(w io.Writer, names []string, rows [][]*string) error {
	return mysqlFixtureRows(w, names, rows, false)
}

func mysqlFixtureColumn(name string) []byte {
	var col []byte
	for _, s := range []string{"def", "", "", "", name, ""} {
		col = append(col, mysqlString(s)...)
	}
	return append(col, 12, 45, 0, 255, 0, 0, 0, 253, 0, 0, 0, 0, 0)
}

func mysqlFixtureRows(w io.Writer, names []string, rows [][]*string, binaryRows bool) error {
	packets := [][]byte{{byte(len(names))}}
	for _, name := range names {
		packets = append(packets, mysqlFixtureColumn(name))
	}
	packets = append(packets, []byte{254, 0, 0, 2, 0})
	for _, row := range rows {
		var data []byte
		if binaryRows {
			data = make([]byte, 1+(2+len(names)+7)/8)
		}
		for i, v := range row {
			if v == nil {
				if binaryRows {
					data[1+(i+2)/8] |= 1 << ((i + 2) % 8)
				} else {
					data = append(data, 251)
				}
			} else {
				data = append(data, mysqlString(*v)...)
			}
		}
		packets = append(packets, data)
	}
	packets = append(packets, []byte{254, 0, 0, 2, 0})
	for i, p := range packets {
		if e := mysqlWrite(w, byte(i+1), p); e != nil {
			return e
		}
	}
	return nil
}
func textRows(rows ...[]string) [][]*string {
	out := make([][]*string, len(rows))
	for i, row := range rows {
		out[i] = make([]*string, len(row))
		for j, v := range row {
			v := v
			out[i][j] = &v
		}
	}
	return out
}
func TestCatalogRootFoldersColumnsAndExplicitCountsUseNativeWire(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch {
		case strings.Contains(q, "CAST(VERSION() AS CHAR) FROM information_schema.schemata"):
			_ = mysqlTextRows(c, []string{"schema_name", "version"}, textRows([]string{"shop", "11.8-fixture"}, []string{"mysql", "11.8-fixture"}))
			return true
		case strings.Contains(q, "GROUP BY routine_type UNION ALL"):
			_ = mysqlTextRows(c, []string{"kind", "cnt"}, textRows([]string{"FUNCTION", "1"}, []string{"TRIGGER", "1"}, []string{"PROCEDURE", "2"}))
			return true
		case strings.Contains(q, "CAST(table_rows AS SIGNED)") && strings.Contains(q, "LIKE LOWER("):
			_ = mysqlTextRows(c, []string{"table_name", "table_rows"}, textRows([]string{"orders", "1234"}))
			return true
		case strings.Contains(q, "CAST(table_name AS CHAR) FROM information_schema.tables"):
			_ = mysqlTextRows(c, []string{"table_name"}, textRows([]string{"orders"}))
			return true
		case strings.Contains(q, "CAST(column_name AS CHAR), CAST(column_type AS CHAR)"):
			_ = mysqlTextRows(c, []string{"column_name", "column_type"}, textRows([]string{"id", "bigint unsigned"}))
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	t.Cleanup(func() { p.Close(context.Background(), cfg.CacheKey()) })
	cat := newCatalog(p)
	ctx := context.Background()
	root, version, e := cat.schemaRoot(ctx, cfg)
	if e != nil || len(root) != 2 || root[0].ID != "db:shop" || !root[0].HasChildren || version == nil || *version != "11.8-fixture" {
		t.Fatal(root, version, e)
	}
	folders, e := cat.schemaChildren(ctx, cfg, model.ParseNodePath("db:shop"), nil, false)
	if e != nil || len(folders) != 5 || folders[2].Label != "Procedures" || folders[2].Detail == nil || *folders[2].Detail != "2" || folders[3].Label != "Functions" || folders[4].Label != "Triggers" {
		t.Fatal(folders, e)
	}
	tableFilter := "ORd"
	tables, e := cat.schemaChildren(ctx, cfg, model.ParseNodePath("db:shop/folder:tables"), &tableFilter, true)
	if e != nil || len(tables) != 1 || tables[0].ID != "db:shop/table:orders" || tables[0].Detail == nil || *tables[0].Detail != "1.2K" {
		t.Fatal(tables, e)
	}
	filter := "i_d%"
	cols, e := cat.schemaChildren(ctx, cfg, model.ParseNodePath("db:shop/table:orders"), &filter, false)
	if e != nil || len(cols) != 1 || cols[0].Label != "id" || cols[0].Detail == nil || *cols[0].Detail != "bigint unsigned" {
		t.Fatal(cols, e)
	}
}
func TestCatalogInvalidPathsFailBeforeNativeConnection(t *testing.T) {
	cat := newCatalog(newPoolManager())
	ctx := context.Background()
	c := model.Config{}
	for _, path := range []string{"", "table:orders", "db:shop/folder:unknown"} {
		if _, e := cat.schemaChildren(ctx, c, model.ParseNodePath(path), nil, false); e == nil {
			t.Fatal("invalid schema path accepted", path)
		}
	}
}

func TestCatalogKeepsBaseFoldersWhenSupplementalMetadataIsDenied(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch {
		case strings.Contains(q, "GROUP BY routine_type"):
			_ = mysqlWrite(c, 1, mysqlError(1142, "42000", "fixture routine metadata denied"))
		case strings.Contains(q, "COUNT(*) FROM information_schema.triggers"):
			_ = mysqlTextRows(c, []string{"cnt"}, textRows([]string{"1"}))
		default:
			return false
		}
		return true
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	t.Cleanup(func() { p.Close(context.Background(), cfg.CacheKey()) })
	nodes, err := newCatalog(p).schemaChildren(context.Background(), cfg, model.ParseNodePath("db:shop"), nil, false)
	if err != nil || len(nodes) != 2 || nodes[0].Label != "Tables" || nodes[1].Label != "Views" {
		t.Fatalf("denied supplemental metadata changed the base folders: %v, %v", nodes, err)
	}
}

func TestCatalogTableDetailCompositeKeysAndOptInEstimate(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch {
		case strings.Contains(q, "AS column_name") && strings.Contains(q, "column_default"):
			_ = mysqlTextRows(c, []string{"column_name", "data_type", "column_type", "is_nullable", "column_default", "column_key", "extra", "column_comment", "collation_name"}, textRows([]string{"id", "bigint", "bigint unsigned", "NO", "0", "PRI", "auto_increment", "identity", ""}, []string{"region", "varchar", "varchar(20)", "YES", "", "PRI", "", "", "utf8mb4_general_ci"}))
			return true
		case strings.HasPrefix(q, "SHOW INDEX FROM"):
			_ = mysqlTextRows(c, []string{"Key_name", "Non_unique", "Seq_in_index", "Column_name", "Index_type"}, textRows([]string{"PRIMARY", "0", "2", "region", "BTREE"}, []string{"PRIMARY", "0", "1", "id", "BTREE"}))
			return true
		case strings.Contains(q, "FROM information_schema.key_column_usage kcu") && !strings.Contains(q, "JOIN"):
			_ = mysqlTextRows(c, []string{"constraint_name", "column_name", "referenced_table_schema", "referenced_table_name", "referenced_column_name"}, textRows([]string{"fk_owner", "owner_id", "auth", "users", "id"}, []string{"fk_owner", "region", "auth", "users", "region"}))
			return true
		case strings.HasPrefix(q, "SHOW CREATE TABLE"):
			_ = mysqlTextRows(c, []string{"Table", "Create Table"}, textRows([]string{"orders", "CREATE TABLE orders (id BIGINT)"}))
			return true
		case strings.Contains(q, "SELECT CAST(table_rows AS SIGNED)"):
			_ = mysqlTextRows(c, []string{"table_rows"}, textRows([]string{"42"}))
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	t.Cleanup(func() { p.Close(context.Background(), cfg.CacheKey()) })
	cat := newCatalog(p)
	path := model.ParseNodePath("db:shop/table:orders")
	d, e := cat.objectDetail(context.Background(), cfg, path, false)
	if e != nil || len(d.Columns) != 2 || len(d.PrimaryKey) != 2 || len(d.Indexes) != 1 || len(d.ForeignKeys) != 1 || d.DDL == nil || d.RowCount != nil {
		t.Fatal(d, e)
	}
	if d.Columns[0].DataType != "bigint unsigned" || d.Columns[0].Nullable || d.Columns[0].Collation != nil || d.Indexes[0].Columns[0] != "id" || d.ForeignKeys[0].RefSchema == nil || *d.ForeignKeys[0].RefSchema != "auth" || len(d.ForeignKeys[0].Columns) != 2 {
		t.Fatal(d)
	}
	d, e = cat.objectDetail(context.Background(), cfg, path, true)
	if e != nil || d.RowCount == nil || *d.RowCount != 42 {
		t.Fatal(d, e)
	}
}

func TestCatalogViewDetailReadsColumnsWithoutTablePrivileges(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch {
		case strings.Contains(q, "AS column_name") && strings.Contains(q, "column_default"):
			_ = mysqlTextRows(c, []string{"column_name", "data_type", "column_type", "is_nullable", "column_default", "column_key", "extra", "column_comment", "collation_name"},
				[][]*string{{ptr("État"), ptr("varchar"), ptr("varchar(5)"), ptr("YES"), nil, nil, nil, nil, ptr("utf8mb4_unicode_ci")}})
		case strings.Contains(q, "FROM information_schema.key_column_usage"):
			_ = mysqlWrite(c, 1, mysqlError(1142, "42000", "fixture key metadata denied"))
		case strings.HasPrefix(q, "SHOW CREATE VIEW"):
			_ = mysqlWrite(c, 1, mysqlError(1142, "42000", "fixture view definition denied"))
		default:
			return false
		}
		return true
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	t.Cleanup(func() { p.Close(context.Background(), cfg.CacheKey()) })
	detail, err := newCatalog(p).objectDetail(context.Background(), cfg, model.ParseNodePath("db:shop/view:clients"), true)
	if err != nil || detail.Kind != model.NodeView || len(detail.Columns) != 1 ||
		detail.Columns[0].Collation == nil || *detail.Columns[0].Collation != "utf8mb4_unicode_ci" ||
		detail.DDL != nil || detail.RowCount != nil || len(detail.Indexes) != 0 || len(detail.ForeignKeys) != 0 {
		t.Fatalf("unexpected view metadata under limited privileges: %+v, %v", detail, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.queries {
		if strings.Contains(q, "SHOW INDEX") || strings.Contains(q, "table_rows") {
			t.Fatalf("view detail queried table-only metadata: %s", q)
		}
	}
}

func TestCatalogRoutineAndTriggerMetadata(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch {
		case strings.Contains(q, "FROM information_schema.parameters"):
			_ = mysqlTextRows(c, []string{"ordinal_position", "parameter_mode", "parameter_name", "dtd_identifier"}, [][]*string{{ptr("0"), nil, nil, ptr("bigint")}, {ptr("1"), ptr("IN"), ptr("p_id"), ptr("bigint")}})
			return true
		case strings.HasPrefix(q, "SHOW CREATE FUNCTION"):
			_ = mysqlTextRows(c, []string{"Function", "sql_mode", "Create Function"}, textRows([]string{"lookup", "", "CREATE FUNCTION lookup"}))
			return true
		case strings.Contains(q, "AS event_manipulation"):
			_ = mysqlTextRows(c, []string{"event_manipulation", "action_timing", "event_object_table"}, textRows([]string{"INSERT", "BEFORE", "orders"}))
			return true
		case strings.HasPrefix(q, "SHOW CREATE TRIGGER"):
			_ = mysqlTextRows(c, []string{"Trigger", "sql_mode", "SQL Original Statement"}, textRows([]string{"audit", "", "CREATE TRIGGER audit"}))
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	t.Cleanup(func() { p.Close(context.Background(), cfg.CacheKey()) })
	cat := newCatalog(p)
	d, e := cat.objectDetail(context.Background(), cfg, model.ParseNodePath("db:shop/function:lookup"), false)
	if e != nil || d.Kind != model.NodeFunction || len(d.Columns) != 2 || d.Columns[0].Name != "(return)" || d.Columns[0].Extra == nil || *d.Columns[0].Extra != "RETURNS" || d.DDL == nil {
		t.Fatal(d, e)
	}
	d, e = cat.objectDetail(context.Background(), cfg, model.ParseNodePath("db:shop/trigger:audit"), false)
	if e != nil || d.Kind != model.NodeTrigger || d.DDL == nil || d.Extra.(map[string]any)["timing"] != "BEFORE" {
		t.Fatal(d, e)
	}
}
func ptr(s string) *string { return &s }

func TestCatalogSearchFiltersKindsAfterPageAndBuildsTypedSnapshotAndGraph(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch {
		case strings.Contains(q, "WHERE LOWER(CAST(table_name AS CHAR))"):
			_ = mysqlTextRows(c, []string{"schema", "name", "type"}, textRows([]string{"shop", "orders", "BASE TABLE"}, []string{"shop", "orders_view", "VIEW"}))
			return true
		case strings.Contains(q, "FROM information_schema.schemata"):
			_ = mysqlTextRows(c, []string{"schema_name"}, textRows([]string{"shop"}))
			return true
		case strings.Contains(q, "FROM information_schema.statistics"):
			_ = mysqlTextRows(c, []string{"table_name", "column_name", "index_name", "non_unique"}, textRows([]string{"orders", "id", "secondary", "1"}, []string{"orders", "id", "PRIMARY", "0"}))
			return true
		case strings.Contains(q, "FROM information_schema.routines"):
			_ = mysqlTextRows(c, []string{"routine_name", "routine_type"}, textRows([]string{"lookup", "FUNCTION"}))
			return true
		case strings.Contains(q, "JOIN information_schema.referential_constraints"):
			_ = mysqlTextRows(c, []string{"table_name", "constraint_name", "column_name", "referenced_table_schema", "referenced_table_name", "referenced_column_name"}, textRows([]string{"orders", "fk", "owner_id", "auth", "users", "id"}))
			return true
		case strings.Contains(q, "COALESCE(NULLIF(column_type"):
			_ = mysqlTextRows(c, []string{"table_name", "column_name", "type", "nullable", "key"}, textRows([]string{"orders", "id", "bigint", "NO", "PRI"}, []string{"orders", "owner_id", "bigint", "NO", ""}))
			return true
		case strings.Contains(q, "FROM information_schema.columns"):
			_ = mysqlTextRows(c, []string{"table_name", "column_name", "column_type"}, textRows([]string{"orders", "id", "bigint"}, []string{"orphan", "name", "varchar(20)"}))
			return true
		case strings.Contains(q, "FROM information_schema.tables"):
			_ = mysqlTextRows(c, []string{"table_name", "table_type"}, textRows([]string{"orders", "BASE TABLE"}, []string{"orders_view", "VIEW"}))
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	t.Cleanup(func() { p.Close(context.Background(), cfg.CacheKey()) })
	cat := newCatalog(p)
	ctx := context.Background()
	hits, e := cat.searchObjects(ctx, cfg, model.ObjectSearchReq{Q: "order", Scope: "all", Limit: 1, Kinds: []string{"view"}})
	if e != nil || !hits.Supported || !hits.Truncated || len(hits.Hits) != 0 || hits.Scanned != 0 {
		t.Fatal(hits, e)
	}
	snap, e := cat.completionSnapshot(ctx, cfg, "shop")
	if e != nil || len(snap.Objects) != 3 || snap.Objects[0].Fields[0].Rank != model.RankPK || snap.Objects[1].Kind != model.ObjView || snap.Objects[2].Name != "orphan" || len(snap.Routines) != 1 || !snap.Routines[0].IsFunction {
		t.Fatal(snap, e)
	}
	graph, e := cat.schemaGraphBulk(ctx, cfg, "shop", 1)
	if e != nil || !graph.Truncated || len(graph.Tables) != 1 || len(graph.Tables[0].Columns) != 2 || !graph.Tables[0].Columns[0].PrimaryKey || !graph.Tables[0].Columns[1].ForeignKey || len(graph.Edges) != 1 || graph.Edges[0].ToSchema != "auth" {
		t.Fatal(graph, e)
	}
}

func TestNativeGrantProofRequiresVisibleDefinerAndTriggerInspection(t *testing.T) {
	for _, tc := range []struct {
		name, grant     string
		views, triggers int
		wantErr         bool
	}{
		{"restricted-write-with-inspection", "GRANT SELECT, INSERT, SHOW VIEW, TRIGGER ON `shop`.* TO `u`@`%`", 0, 0, false},
		{"query-missing-view-inspection", "GRANT SELECT ON `shop`.* TO `u`@`%`", 0, 0, true},
		{"definer-view", "GRANT SELECT, SHOW VIEW ON `shop`.* TO `u`@`%`", 1, 0, true},
		{"write-hidden-triggers", "GRANT INSERT ON `shop`.* TO `u`@`%`", 0, 0, true},
		{"visible-cross-scope-trigger", "GRANT INSERT, TRIGGER ON `shop`.* TO `u`@`%`", 0, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
				switch {
				case q == "SHOW GRANTS":
					_ = mysqlTextRows(c, []string{"grants"}, textRows([]string{tc.grant}))
					return true
				case strings.Contains(q, "FROM information_schema.views"):
					_ = mysqlTextRows(c, []string{"count"}, textRows([]string{fmt.Sprint(tc.views)}))
					return true
				case strings.Contains(q, "FROM information_schema.triggers"):
					_ = mysqlTextRows(c, []string{"count"}, textRows([]string{fmt.Sprint(tc.triggers)}))
					return true
				}
				return false
			})
			cfg := fixtureConfig(f)
			p := newPoolManager()
			defer p.Close(context.Background(), cfg.CacheKey())
			grants, e := newCatalog(p).nativeGrants(context.Background(), cfg)
			if (e != nil) != tc.wantErr {
				t.Fatal(grants, e)
			}
			if !tc.wantErr {
				broad := false
				for _, g := range grants {
					broad = broad || g.Child == "" && g.Operation == "db_data"
				}
				if !broad {
					t.Fatal("hidden FK cascades need explicit broad data ceiling", grants)
				}
			}
		})
	}
}
