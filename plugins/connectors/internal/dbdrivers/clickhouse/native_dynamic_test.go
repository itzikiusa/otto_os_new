package clickhouse

import (
	"bytes"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2/lib/chcol"
	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/shopspring/decimal"
)

func TestApprovedDynamicWireVersionsRetainTypedNullableRowsAcrossBlocks(t *testing.T) {
	for _, major := range []uint64{24, 26} {
		t.Run(fmt.Sprint(major), func(t *testing.T) {
			// Decode two blocks through one result object. The dynamic dictionary changes
			// between blocks; no discriminator index may retain a stale child type.
			result := newNativeResult(time.UTC)
			for pass := range 2 {
				c, e := column.Type("Dynamic").Column("value", &column.ServerContext{Revision: proto.Version, Timezone: time.UTC, VersionMajor: major, VersionMinor: 10})
				if e != nil {
					t.Fatal(e)
				}
				values := []chcol.Dynamic{chcol.NewDynamicWithType(int64(9007199254740993), "Int64"), chcol.NewDynamic(nil)}
				expected := []any{"9007199254740993", nil}
				if pass == 1 {
					values = []chcol.Dynamic{chcol.NewDynamicWithType(decimal.RequireFromString("-0.000001"), "Decimal(18,6)"), chcol.NewDynamic(nil)}
					expected = []any{"-0.000001", nil}
				}
				for _, v := range values {
					if e = c.AppendRow(v); e != nil {
						t.Fatal(e)
					}
				}
				var b proto.Block
				if e = b.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, scalarNativeInput{c}))), proto.Version, result); e != nil {
					t.Fatal(major, pass, e)
				}
				got := []any{result.Row(0)[0], result.Row(1)[0]}
				if !reflect.DeepEqual(got, expected) {
					t.Fatal(major, pass, got, expected)
				}
			}
		})
	}
}
