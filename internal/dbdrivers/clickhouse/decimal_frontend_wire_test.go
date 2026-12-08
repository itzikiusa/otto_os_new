package clickhouse

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/shopspring/decimal"

	"otto/internal/dbdrivers/model"
)

// This same independently authored serialized result fixture is consumed by
// frontend JSON.parse and grid/edit callbacks. Neither transport input below is
// built from the fixture: it is only the expected output of production decoding.
func TestDecimal186QueryJSONBoundaryRetainsStringScaleAndNull(t *testing.T) {
	golden, err := os.ReadFile("testdata/decimal186-api-wire.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected model.QueryResult
	if err := json.Unmarshal(golden, &expected); err != nil {
		t.Fatal(err)
	}

	const response = `{"meta":[{"name":"amount","type":"Nullable(Decimal(18,6))"}],"data":[["999999999999.999999"],["999999999999.999998"],["-999999999999.999999"],["-0.000001"],["0.000000"],["1.230000"],[null]]}`
	raw, exception, err := parseReply(response)
	if err != nil || exception != nil {
		t.Fatal(exception, err)
	}
	httpResult := model.EmptyResult()
	httpResult.Columns = raw.Meta
	httpResult.Rows = raw.Data

	// Encode all six exact coefficients and a genuine null in one Nullable
	// column. The resulting name, type and every row must come from the actual
	// block decoder; assigning expected metadata or appending nil would hide bugs.
	col, err := column.Type("Nullable(Decimal(18,6))").Column("amount", &column.ServerContext{Revision: proto.Version, Timezone: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		"999999999999.999999",
		"999999999999.999998",
		"-999999999999.999999",
		"-0.000001",
		"0.000000",
		"1.230000",
	} {
		exact, err := decimal.NewFromString(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := col.AppendRow(exact); err != nil {
			t.Fatal(err)
		}
	}
	if err := col.AppendRow(nil); err != nil {
		t.Fatal(err)
	}
	var encodedBlock proto.Buffer
	input := proto.Input{{Name: "amount", Data: scalarNativeInput{col}}}
	if err := (proto.Block{Columns: len(input), Rows: col.Rows()}).EncodeBlock(&encodedBlock, proto.Version, input); err != nil {
		t.Fatal(err)
	}
	decoded := newNativeResult(time.UTC)
	var block proto.Block
	if err := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedBlock.Buf)), proto.Version, decoded); err != nil {
		t.Fatal(err)
	}
	if block.Columns != 1 || block.Rows != 7 {
		t.Fatalf("native block shape changed: columns=%d rows=%d", block.Columns, block.Rows)
	}
	nativeResult := model.EmptyResult()
	nativeResult.Columns = decoded.Columns
	for i := 0; i < block.Rows; i++ {
		nativeResult.Rows = append(nativeResult.Rows, decoded.Row(i))
	}

	for name, result := range map[string]model.QueryResult{"http": httpResult, "ch-go-native": nativeResult} {
		t.Run(name, func(t *testing.T) {
			encoded, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var parsed model.QueryResult
			if err := json.Unmarshal(encoded, &parsed); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(parsed.Rows, expected.Rows) || !reflect.DeepEqual(parsed.Columns, expected.Columns) {
				t.Fatalf("API strings/types changed: %s", encoded)
			}
			for i, row := range parsed.Rows {
				if row[0] != nil {
					if _, ok := row[0].(string); !ok {
						t.Fatalf("row%d became a JSON number: %#v", i, row[0])
					}
				}
			}
		})
	}
}
