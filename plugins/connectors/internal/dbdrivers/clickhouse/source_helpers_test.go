package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"math/big"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"reflect"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
)

// These cases preserve the literal inputs/expectations of the named source
// tests. They supplement wire/lifecycle regressions rather than replacing them.
func TestSourceIPv6EndpointsAreBracketedOnce(t *testing.T) {
	for _, c := range []struct {
		host string
		port uint16
		want string
	}{{"::1", 8123, "[::1]:8123"}, {"[::1]", 9000, "[::1]:9000"}, {"db.example", 8123, "db.example:8123"}} {
		if got := hostPort(c.host, c.port); got != c.want {
			t.Fatal(c, got)
		}
	}
}
func TestSourceLiteralAndIdentifierEscaping(t *testing.T) {
	for _, c := range []struct {
		input, want string
		identifier  bool
	}{{"plain", "plain", false}, {"o'brien", "o''brien", false}, {"a'b'c", "a''b''c", false}, {"plain", "plain", true}, {"we`ird", "we``ird", true}, {"evil\\", "evil\\\\", false}, {"a\\'b", "a\\\\''b", false}, {"t\\", "t\\\\", true}, {"a\\`b", "a\\\\``b", true}} {
		got := escape(c.input)
		if c.identifier {
			got = escapeIdentifier(c.input)
		}
		if got != c.want {
			t.Fatal(c, got)
		}
	}
}
func TestSourceNativePortRecognition(t *testing.T) {
	for _, c := range []struct {
		port uint16
		want bool
	}{{9000, true}, {9440, true}, {19000, true}, {19440, true}, {8123, false}, {8443, false}, {18123, false}, {3306, false}} {
		if got := isNativePort(c.port); got != c.want {
			t.Fatal(c, got)
		}
	}
}
func TestSourceValueScalarsAndBrowserPrecision(t *testing.T) {
	maximum128, _ := new(big.Int).SetString("170141183460469231731687303715884105727", 10)
	for _, c := range []struct {
		ty          string
		value, want any
	}{{"Nullable(String)", nil, nil}, {"Int32", int32(-7), int64(-7)}, {"UInt64", uint64(5), "5"}, {"Float64", float64(1.5), float64(1.5)}, {"String", []byte("hello"), "hello"}, {"Int128", maximum128, "170141183460469231731687303715884105727"}, {"UInt64", uint64(math.MaxUint64), "18446744073709551615"}, {"Int64", int64(math.MinInt64), "-9223372036854775808"}} {
		if got := nativeScalar(c.value, c.ty); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s: %#v != %#v", c.ty, got, c.want)
		}
	}
}
func TestSourceNativeMapEnumsUseLabelsWithoutLosingDuplicates(t *testing.T) {
	for _, size := range []uint64{1, 2} {
		var payload proto.Buffer
		payload.PutUInt64(size)
		keys := new(proto.ColStr)
		for i := uint64(0); i < size; i++ {
			keys.Append("key")
		}
		keys.EncodeColumn(&payload)
		for i := uint64(0); i < size; i++ {
			payload.PutInt8(1)
		}
		result := newNativeResult(time.UTC)
		var block proto.Block
		input := rawNativeInput{ty: "Map(String, Enum8('yes' = 1))", rows: 1, data: payload.Buf}
		if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, input))), proto.Version, result); e != nil {
			t.Fatal(e)
		}
		expected := []any{}
		for i := uint64(0); i < size; i++ {
			expected = append(expected, []any{"key", "yes"})
		}
		if got := result.Row(0)[0]; !reflect.DeepEqual(got, expected) {
			t.Fatal(got, expected)
		}
	}
}
func TestSourceSingleSelectCountsKeywordsConservatively(t *testing.T) {
	for _, c := range []struct {
		sql  string
		want bool
	}{{"SELECT 1", true}, {"select count() from t", true}, {"SELECT x FROM t WHERE x IN (SELECT x FROM s)", false}, {"SELECT 1 UNION ALL SELECT 2", false}, {"SELECT 'select'", false}, {"SHOW TABLES", false}} {
		if got := singleSelect(c.sql); got != c.want {
			t.Fatal(c, got)
		}
	}
}

func TestSourceDetectsStatementsThatReturnRowsAll19Assertions(t *testing.T) {
	raw, e := os.ReadFile("testdata/source-read-routing.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases struct {
		Cases []struct {
			SQL  string
			Want bool
		}
	}
	if e = json.Unmarshal(raw, &cases); e != nil {
		t.Fatal(e)
	}
	if len(cases.Cases) != 19 {
		t.Fatal("source assertion set changed")
	}
	var parser runRecording
	if e = json.Unmarshal(raw, &parser); e != nil {
		t.Fatal(e)
	}
	for _, c := range cases.Cases {
		class, e := sqlutil.ReadClassWithParser(context.Background(), parser, sqlutil.Clickhouse, c.SQL)
		if e != nil || class.ReturnsRows() != c.Want {
			t.Fatalf("%q: rows=%v want=%v error=%v", c.SQL, class.ReturnsRows(), c.Want, e)
		}
	}
}

func TestSourceSingleSelectLiteralCases(t *testing.T) {
	for _, c := range []struct {
		sql  string
		want bool
	}{{"SELECT * FROM t FORMAT JSON", true}, {"select 1 settings max_threads = 1", true}, {"SELECT 1 UNION ALL SELECT 2", false}, {"SELECT * FROM t WHERE id IN (SELECT id FROM u)", false}, {"SHOW TABLES", false}, {"SELECT selected_at FROM t", true}} {
		if got := singleSelect(c.sql); got != c.want {
			t.Fatal(c, got)
		}
	}
}
func TestSourceBulkGraphAllTenAssertions(t *testing.T) {
	tables := rawRows{Data: [][]any{{"a", "MergeTree"}, {"b_mv", "MaterializedView"}, {"c", "MergeTree"}}}
	columns := rawRows{Data: [][]any{{"a", "id", "UInt64", json.Number("1")}, {"a", "note", "Nullable(String)", json.Number("0")}, {"b_mv", "x", "Int32", "0"}}}
	graph := buildBulkGraph("shop", tables, columns, 2)
	if !graph.Truncated {
		t.Fatal("source truncated")
	}
	if len(graph.Tables) != 2 {
		t.Fatal(graph.Tables)
	}
	if graph.Tables[0].ID != "db:shop/table:a" {
		t.Fatal(graph.Tables[0])
	}
	if len(graph.Tables[0].Columns) != 2 {
		t.Fatal(graph.Tables[0].Columns)
	}
	if !graph.Tables[0].Columns[0].PrimaryKey {
		t.Fatal("source primary key")
	}
	if !graph.Tables[0].Columns[1].Nullable || graph.Tables[0].Columns[1].PrimaryKey {
		t.Fatal("source nullable/non-primary")
	}
	if graph.Tables[1].Kind != model.NodeView {
		t.Fatal("source view")
	}
	if len(graph.Edges) != 0 {
		t.Fatal(graph.Edges)
	}
	graph = buildBulkGraph("shop", tables, columns, 3)
	if graph.Truncated {
		t.Fatal("source full graph")
	}
	if len(graph.Tables[2].Columns) != 0 {
		t.Fatal("source table without columns")
	}
}

func TestSourceTransportSelectedByPortAllEightAssertions(t *testing.T) {
	for _, c := range []struct {
		port uint16
		want transport
	}{{8123, transportHTTP}, {8443, transportHTTP}, {18123, transportHTTP}, {9000, transportNative}, {9440, transportNative}, {19000, transportNative}, {19440, transportNative}, {34567, transportHTTP}} {
		if got := transportFor(fixtureConfig(c.port)); got != c.want {
			t.Fatal(c, got)
		}
	}
}
func TestSourceValueArraysAndTupleEncoded(t *testing.T) {
	numbers := new(proto.ColInt32)
	numbers.AppendArr([]int32{1, 2, 3})
	array := proto.NewArray[int32](numbers)
	array.Offsets.Append(3)
	stringColumn := new(proto.ColStr)
	stringColumn.Append("a")
	integer := new(proto.ColInt32)
	integer.Append(9)
	for _, c := range []struct {
		input proto.ColInput
		want  any
	}{{array, []any{int64(1), int64(2), int64(3)}}, {proto.ColTuple{stringColumn, integer}, []any{"a", int64(9)}}} {
		result := newNativeResult(time.UTC)
		var block proto.Block
		if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, c.input))), proto.Version, result); e != nil {
			t.Fatal(e)
		}
		if got := result.Row(0)[0]; !reflect.DeepEqual(got, c.want) {
			t.Fatal(got, c.want)
		}
	}
}
