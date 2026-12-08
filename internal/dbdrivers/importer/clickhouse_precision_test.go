package importer

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestClickHouseExactParserRetainsSparseUnionDuplicateOrderAndNulls(t *testing.T) {
	input := []byte(`[{"z":999999999999.999999,"a":null,"z":999999999999.999998},{"b":[-999999999999.999999,null],"a":1.230000}]`)
	parsed, err := ParseClickHouseRows(JSON, input)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(parsed.Columns, []string{"z", "a", "b"}) {
		t.Fatal(parsed.Columns)
	}
	sql, err := BuildInsertBatch("t", parsed.Columns, parsed.Rows, Clickhouse)
	if err != nil {
		t.Fatal(err)
	}
	const want = "INSERT INTO `t` (`z`, `a`, `b`) VALUES (999999999999.999998, NULL, NULL), (NULL, 1.230000, '[-999999999999.999999,null]')"
	if sql != want {
		t.Fatalf("exact sparse/duplicate shape: %s", sql)
	}
	ordinary, err := ParseRows(JSON, input)
	if err != nil {
		t.Fatal(err)
	}
	for _, flavor := range []Flavor{Mysql, Postgres, Clickhouse} {
		legacy, err := BuildInsertBatch("t", ordinary.Columns, ordinary.Rows, flavor)
		if err != nil || strings.Contains(legacy, "999999999999.999999") {
			t.Fatal("default source materialization changed", flavor, legacy, err)
		}
	}
}

func TestClickHouseExactImportKeepsDefaultRejectionsAndExpansionLimit(t *testing.T) {
	for _, format := range []Format{JSON, NDJSON} {
		for _, bad := range []string{`{"n":1e400}`, `{"n":"\ud800"}`, `{"n":` + strings.Repeat("[", 129) + "0" + strings.Repeat("]", 129) + `}`, `42`} {
			input := bad
			if format == JSON {
				input = "[" + bad + "]"
			}
			_, ordinary := ParseRows(format, []byte(input))
			_, exact := ParseClickHouseRows(format, []byte(input))
			if ordinary == nil || exact == nil || ordinary.Error() != exact.Error() {
				t.Fatalf("source acceptance differs: %q %v %v", input, ordinary, exact)
			}
		}
	}
	var sparse strings.Builder
	sparse.WriteByte('[')
	for i := 0; i < 1415; i++ {
		if i > 0 {
			sparse.WriteByte(',')
		}
		fmt.Fprintf(&sparse, `{"k%d":1}`, i)
	}
	sparse.WriteByte(']')
	_, ordinary := ParseRows(JSON, []byte(sparse.String()))
	_, exact := ParseClickHouseRows(JSON, []byte(sparse.String()))
	if ordinary == nil || exact == nil || ordinary.Error() != exact.Error() || !strings.Contains(exact.Error(), "expanded cells") {
		t.Fatal("sparse expansion limit changed", ordinary, exact)
	}
	for _, format := range []Format{CSV, TSV} {
		input := []byte("amount\n-999999999999.999999\n")
		if format == TSV {
			input = []byte("amount\n-0.000001\n")
		}
		ordinary, e1 := ParseRows(format, input)
		exact, e2 := ParseClickHouseRows(format, input)
		if e1 != nil || e2 != nil || !reflect.DeepEqual(ordinary, exact) {
			t.Fatal("delimited semantics changed", ordinary, exact, e1, e2)
		}
	}
}
