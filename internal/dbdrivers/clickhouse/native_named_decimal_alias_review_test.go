package clickhouse

import (
	"testing"

	"github.com/ClickHouse/ch-go/proto"
)

func TestNativeTransferNamedTupleDecimalAliasesRemainEquivalent(t *testing.T) {
	for _, pair := range [][2]string{
		{"Tuple(amount Decimal64(6))", "Tuple(amount Decimal(18,6))"},
		{"Array(Tuple(amount Nullable(Decimal64(6)), at DateTime64(6,'UTC')))", "Array(Tuple(amount Nullable(Decimal(18,6)), at DateTime64(6,'UTC')))"},
		{"Nested(amount Decimal128(12), note String)", "Nested(amount Decimal(38,12), note String)"},
	} {
		if !bulkSchemaTypeEqual(proto.ColumnType(pair[0]), proto.ColumnType(pair[1])) {
			t.Fatalf("equivalent named physical decimal schema rejected: %q versus %q", pair[0], pair[1])
		}
	}
	for _, pair := range [][2]string{
		{"Tuple(amount Decimal64(6))", "Tuple(other Decimal(18,6))"},
		{"Tuple(amount Decimal64(6))", "Tuple(amount Decimal(18,5))"},
		{"Tuple(a Decimal64(6), b Decimal64(6))", "Tuple(b Decimal(18,6), a Decimal(18,6))"},
	} {
		if bulkSchemaTypeEqual(proto.ColumnType(pair[0]), proto.ColumnType(pair[1])) {
			t.Fatalf("different field names/order/scale accepted: %q versus %q", pair[0], pair[1])
		}
	}
}
