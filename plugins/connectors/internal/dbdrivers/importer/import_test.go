package importer

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestParseDelimitedSourceSemantics(t *testing.T) {
	table, err := ParseRows(CSV, []byte("a,b\r\n\"hello,\nworld\",\"x\"\"y\"\r\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := Table{[]string{"a", "b"}, [][]any{{"hello,\nworld", "x\"y"}}}
	if !reflect.DeepEqual(table, want) {
		t.Fatalf("%#v", table)
	}
	for _, input := range []string{"a,b\nonlyone", "a,b\nx,y,z"} {
		if _, err := ParseRows(CSV, []byte(input)); err == nil || !strings.Contains(err.Error(), "row 2") {
			t.Fatal(err)
		}
	}
	if _, err := ParseRows(CSV, []byte{255}); err == nil {
		t.Fatal("invalid utf8 accepted")
	}
}
func TestJSONObjectUnionMissingNullExactNumbers(t *testing.T) {
	tab, err := ParseRows(JSON, []byte(`[{"z":18446744073709551615,"a":1},{"b":false}]`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tab.Columns, []string{"z", "a", "b"}) {
		t.Fatal(tab.Columns)
	}
	if tab.Rows[0][0] != json.Number("18446744073709551615") || tab.Rows[1][0] != nil {
		t.Fatal(tab.Rows)
	}
	if _, err = ParseRows(NDJSON, []byte("{\"a\":1}\n\n{\"b\":2}")); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{`[]`, `[{}]`, `[1]`, `{}`, `[{"a":1}] trailing`} {
		if _, err := ParseRows(JSON, []byte(input)); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
}
func TestSparseExpansionBoundBeforeDenseAllocation(t *testing.T) {
	var b strings.Builder
	b.WriteByte('[')
	for i := 0; i < 2001; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"k%d":1}`, i)
	}
	b.WriteByte(']')
	if _, err := ParseRows(JSON, []byte(b.String())); err == nil || !strings.Contains(err.Error(), "expanded cells") {
		t.Fatal(err)
	}
}
func TestLiteralEscapingAndBatching(t *testing.T) {
	for _, flavor := range []Flavor{Mysql, Clickhouse, Postgres} {
		got, err := SQLLiteral("x\\'; DROP t;--", flavor)
		if err != nil {
			t.Fatal(err)
		}
		want := `'x\\''; DROP t;--'`
		if flavor == Postgres {
			want = `'x\''; DROP t;--'`
		}
		if got != want {
			t.Fatalf("%d %s want %s", flavor, got, want)
		}
	}
	got, err := BuildInsertBatch("t`\\", []string{"a`"}, [][]any{{"x\\"}, {}}, Clickhouse)
	if err != nil {
		t.Fatal(err)
	}
	if got != "INSERT INTO `t``\\\\` (`a```) VALUES ('x\\\\'), (NULL)" {
		t.Fatal(got)
	}
	batches, err := BuildInsertStatements("t", []string{"a"}, [][]any{{json.Number("9007199254740993")}, {true}, {nil}}, 0, Postgres)
	if err != nil || len(batches) != 3 || !strings.Contains(batches[0], "9007199254740993") {
		t.Fatal(batches, err)
	}
}
func TestCoerceScalarSourceRules(t *testing.T) {
	for _, c := range []struct {
		in   string
		want any
	}{{"  ", nil}, {" TrUe ", true}, {"42", json.Number("42")}, {"001", json.Number("1")}, {"NaN", "NaN"}, {"  text  ", "  text  "}} {
		if got := CoerceScalar(c.in); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%q %#v != %#v", c.in, got, c.want)
		}
	}
}

func TestNonASCIIWhitespaceCanBeDelimitedHeader(t *testing.T) {
	tab, e := ParseRows(CSV, []byte("\u00a0"))
	if e != nil || len(tab.Columns) != 1 || tab.Columns[0] != "\u00a0" {
		t.Fatal(tab, e)
	}
}
