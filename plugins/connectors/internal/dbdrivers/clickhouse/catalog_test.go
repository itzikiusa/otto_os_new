package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

type catalogFixture struct {
	mu      sync.Mutex
	queries []string
	reply   func(string) (rawRows, error)
}

func (f *catalogFixture) rows(_ context.Context, _ model.Config, sql string, _ queryOptions) (rawRows, error) {
	f.mu.Lock()
	f.queries = append(f.queries, sql)
	f.mu.Unlock()
	return f.reply(sql)
}
func (f *catalogFixture) text(_ context.Context, _ model.Config, sql string, _ queryOptions) (string, error) {
	f.mu.Lock()
	f.queries = append(f.queries, sql)
	f.mu.Unlock()
	return "", errors.New("SHOW CREATE privilege denied")
}
func TestCatalogRootKeepsStableUserThenSystemOrder(t *testing.T) {
	f := &catalogFixture{reply: func(sql string) (rawRows, error) {
		if sql != "SELECT name, version() FROM system.databases ORDER BY name" {
			t.Fatal(sql)
		}
		return rawRows{Data: [][]any{{"INFORMATION_SCHEMA", " 26.9.2 "}, {"alpha"}, {"information_schema"}, {"system"}, {"zeta"}}}, nil
	}}
	got, version, e := (catalogue{queries: f}).SchemaRootWithVersion(context.Background(), fixtureConfig(8123))
	if e != nil {
		t.Fatal(e)
	}
	if version == nil || *version != "26.9.2" {
		t.Fatalf("missing server version: %v", version)
	}
	names := []string{}
	for _, n := range got {
		names = append(names, n.Label)
		if !n.HasChildren || n.ID != "db:"+n.Label || n.Kind != model.NodeDatabase {
			t.Fatal(n)
		}
	}
	if !reflect.DeepEqual(names, []string{"alpha", "zeta", "INFORMATION_SCHEMA", "information_schema", "system"}) {
		t.Fatal(names)
	}
}
func TestCatalogSearchUsesSourceLimitBeforeKindFiltering(t *testing.T) {
	f := &catalogFixture{reply: func(sql string) (rawRows, error) {
		if !strings.Contains(sql, "positionCaseInsensitive(name, 'a''b') > 0") || !strings.Contains(sql, "AND database = 'selected'") || !strings.HasSuffix(sql, "ORDER BY database, name LIMIT 3") {
			t.Fatal(sql)
		}
		return rawRows{Data: [][]any{{"db", "first", "MergeTree"}, {"db", "view", "MaterializedView"}, {"other", "clipped", "View"}}}, nil
	}}
	schema := "selected"
	got, e := (catalogue{queries: f}).SearchObjects(context.Background(), fixtureConfig(8123), model.ObjectSearchReq{Q: "a'b", Schema: &schema, Kinds: []string{"view"}, Limit: 2})
	if e != nil {
		t.Fatal(e)
	}
	if !got.Truncated || !got.Supported || got.Scanned != 1 || len(got.Hits) != 1 || got.Hits[0].Kind != model.NodeView || got.Hits[0].Path != "db:db/table:view" {
		t.Fatal(got)
	}
}
func TestCatalogObjectDetailRetainsPrimaryDefaultAndOptionalDDL(t *testing.T) {
	f := &catalogFixture{reply: func(sql string) (rawRows, error) {
		if strings.HasPrefix(sql, "SELECT name, type, default_kind") {
			return rawRows{Data: [][]any{{"pk", "UInt64", "DEFAULT", "7", "identity", uint64(1)}, {"maybe", "Nullable(String)", "", "", "", uint64(0)}}}, nil
		}
		if strings.HasPrefix(sql, "SELECT engine, partition_key") {
			return rawRows{Data: [][]any{{"MergeTree", "toYYYYMM(day)", "pk", "pk", "9223372036854775807"}}}, nil
		}
		t.Fatal(sql)
		return rawRows{}, nil
	}}
	got, e := (catalogue{queries: f}).ObjectDetail(context.Background(), fixtureConfig(8123), model.ParseNodePath("db:analytics/table:items"))
	if e != nil {
		t.Fatal(e)
	}
	if got.DDL != nil || got.RowCount == nil || *got.RowCount != 9223372036854775807 || len(got.Columns) != 2 || !reflect.DeepEqual(got.PrimaryKey, []string{"pk"}) {
		t.Fatal(got)
	}
	if got.Columns[0].Default == nil || *got.Columns[0].Default != "DEFAULT 7" || got.Columns[0].Key == nil || *got.Columns[0].Key != "PRI" || !got.Columns[1].Nullable {
		t.Fatal(got.Columns)
	}
	if got.Extra.(map[string]any)["sorting_key"] != "pk" {
		t.Fatal(got.Extra)
	}
}

func TestBulkGraphKeepsSourceTruthyFlagsOrderAndClipping(t *testing.T) {
	tables := rawRows{Data: [][]any{{"a", "MergeTree"}, {"b", "View"}, {"clipped", "MergeTree"}}}
	columns := rawRows{Data: [][]any{{"b", "nullable", "Nullable(UInt8)", true}, {"a", "numeric", "UInt8", json.Number("1")}, {"a", "text", "UInt8", "1"}, {"clipped", "hidden", "String", false}}}
	got := buildBulkGraph("analytics", tables, columns, 2)
	if !got.Relationships || !got.Truncated || len(got.Edges) != 0 || len(got.Tables) != 2 || got.Tables[0].ID != "db:analytics/table:a" || got.Tables[1].Kind != model.NodeView {
		t.Fatal(got)
	}
	if len(got.Tables[0].Columns) != 2 || got.Tables[0].Columns[0].Name != "numeric" || !got.Tables[0].Columns[0].PrimaryKey || !got.Tables[0].Columns[1].PrimaryKey || !got.Tables[1].Columns[0].PrimaryKey || !got.Tables[1].Columns[0].Nullable {
		t.Fatal(got.Tables)
	}
}
