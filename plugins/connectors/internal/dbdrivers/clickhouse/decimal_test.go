package clickhouse

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/shopspring/decimal"
)

// This matrix intentionally corrects source Display bugs under explicit user
// approval. Its golden values come from Python's independent exact decimal
// implementation and hand-authored Decimal(18,6) cases, never float64.
func TestApprovedDecimalExactAllWidthsAndScales(t *testing.T) {
	raw, e := os.ReadFile("testdata/decimal-correctness.json")
	if e != nil {
		t.Fatal(e)
	}
	var corpus struct {
		Cases []struct {
			Type             string
			Precision, Scale int
			Input, Expected  string
		}
	}
	if e = json.Unmarshal(raw, &corpus); e != nil {
		t.Fatal(e)
	}
	if len(corpus.Cases) != 1021 {
		t.Fatal("decimal matrix changed", len(corpus.Cases))
	}
	failures := 0
	for _, c := range corpus.Cases {
		col, e := column.Type(c.Type).Column("amount", &column.ServerContext{Revision: proto.Version, Timezone: time.UTC})
		if e != nil {
			t.Fatal(c.Type, e)
		}
		exact, e := decimal.NewFromString(c.Input)
		if e != nil {
			t.Fatal(e)
		}
		if e = col.AppendRow(exact); e != nil {
			t.Fatal(c, e)
		}
		result := newNativeResult(time.UTC)
		var block proto.Block
		if e = block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, scalarNativeInput{col}))), proto.Version, result); e != nil {
			t.Fatal(c, e)
		}
		if got := result.Row(0)[0]; got != c.Expected {
			failures++
			if failures <= 5 {
				t.Logf("%s input=%s got=%#v expected=%s", c.Type, c.Input, got, c.Expected)
			}
		}
	}
	if failures != 0 {
		t.Fatalf("%d/%d exact decimal wire expectations failed", failures, len(corpus.Cases))
	}
}
func TestApprovedDecimal186NullableNestedAndDuplicateMaps(t *testing.T) {
	// Map(String,Array(Nullable(Decimal(18,6)))) with two duplicate keys. All
	// offsets, null masks and coefficients are actual native encoded payloads.
	var payload proto.Buffer
	payload.PutUInt64(2)
	keys := new(proto.ColStr)
	keys.AppendArr([]string{"k", "k"})
	keys.EncodeColumn(&payload)
	payload.PutUInt64(1)
	payload.PutUInt64(3)
	payload.PutUInt8(1)
	payload.PutUInt8(0)
	payload.PutUInt8(0)
	payload.PutInt64(0)
	payload.PutInt64(-1)
	payload.PutInt64(1000001)
	input := rawNativeInput{ty: "Map(String, Array(Nullable(Decimal(18,6))))", rows: 1, data: payload.Buf}
	result := newNativeResult(time.UTC)
	var block proto.Block
	if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, input))), proto.Version, result); e != nil {
		t.Fatal(e)
	}
	want := []any{[]any{"k", []any{nil}}, []any{"k", []any{"-0.000001", "1.000001"}}}
	if got := result.Row(0)[0]; !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
}

// This is a typed codec proof, not a throughput or live-server benchmark. No
// interactive nativeResult, Row(), cell conversion, JSON or reflection is used.
func TestApprovedDecimalTypedBulkPreservesCoefficientsAndScale(t *testing.T) {
	const rows = 100000
	a, b := make(proto.ColDecimal32, rows), make(proto.ColDecimal64, rows)
	c, d := make(proto.ColDecimal128, rows), make(proto.ColDecimal256, rows)
	wide128 := []proto.Int128{proto.Int128FromInt(0), proto.Int128FromInt(-1), {Low: ^uint64(0), High: 0x123456789abcdef}, {Low: 1, High: ^uint64(0)}}
	wide256 := []proto.Int256{proto.Int256FromInt(0), proto.Int256FromInt(-1), {Low: proto.UInt128{Low: ^uint64(0), High: ^uint64(0)}, High: proto.UInt128{Low: ^uint64(0), High: 0x123456789abcdef}}, {Low: proto.UInt128{Low: 1}, High: proto.UInt128{Low: ^uint64(0), High: ^uint64(0)}}}
	for i := range rows {
		a[i] = proto.Decimal32((i%3 - 1) * 999999999)
		b[i] = proto.Decimal64(int64(i%3-1) * 999999999999999999)
		c[i] = proto.Decimal128(wide128[i%len(wide128)])
		d[i] = proto.Decimal256(wide256[i%len(wide256)])
	}
	types := []proto.ColumnType{"Decimal(9,2)", "Decimal(18,6)", "Decimal(38,18)", "Decimal(76,38)"}
	source := []proto.Column{&a, &b, &c, &d}
	input := make([]proto.InputColumn, len(source))
	names := []string{"d32", "amount", "d128", "d256"}
	for i := range input {
		input[i] = proto.InputColumn{Name: names[i], Data: proto.Alias(source[i], types[i])}
	}
	var encoded proto.Buffer
	block := proto.Block{Columns: len(input), Rows: rows}
	if e := block.EncodeBlock(&encoded, proto.Version, input); e != nil {
		t.Fatal(e)
	}
	var aa proto.ColDecimal32
	var bb proto.ColDecimal64
	var cc proto.ColDecimal128
	var dd proto.ColDecimal256
	target := []proto.Column{&aa, &bb, &cc, &dd}
	result := make(proto.Results, len(target))
	for i := range result {
		result[i] = proto.ResultColumn{Name: names[i], Data: proto.Alias(target[i], types[i])}
	}
	var decoded proto.Block
	if e := decoded.DecodeBlock(proto.NewReader(bytes.NewReader(encoded.Buf)), proto.Version, result); e != nil {
		t.Fatal(e)
	}
	if decoded.Rows != rows || decoded.Columns != 4 {
		t.Fatal(decoded)
	}
	if !slices.Equal(a, aa) || !slices.Equal(b, bb) || !slices.Equal(c, cc) || !slices.Equal(d, dd) {
		t.Fatal("typed decimal coefficients changed")
	}
	// Re-encoding verifies exact declared precision/scale and byte payloads, as
	// well as coefficients too large for int64 and signed two's-complement data.
	for i := range input {
		input[i].Data = proto.Alias(target[i], types[i])
	}
	var replay proto.Buffer
	if e := decoded.EncodeBlock(&replay, proto.Version, input); e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(encoded.Buf, replay.Buf) {
		t.Fatal("decimal block metadata or payload changed")
	}
	t.Logf("typed block proof: %d rows, four decimal widths, %d encoded bytes", rows, len(encoded.Buf))
}

func TestApprovedDecimalExplicitWidthMetadataAliases(t *testing.T) {
	cases := []struct {
		ty  string
		col proto.Column
	}{
		{"Decimal32(6)", &proto.ColDecimal32{1, -1, 0}},
		{"Decimal64(6)", &proto.ColDecimal64{1, -1, 0}},
		{"Decimal128(6)", &proto.ColDecimal128{proto.Decimal128(proto.Int128FromInt(1)), proto.Decimal128(proto.Int128FromInt(-1)), proto.Decimal128(proto.Int128FromInt(0))}},
		{"Decimal256(6)", &proto.ColDecimal256{proto.Decimal256(proto.Int256FromInt(1)), proto.Decimal256(proto.Int256FromInt(-1)), proto.Decimal256(proto.Int256FromInt(0))}},
	}
	for _, c := range cases {
		t.Run(c.ty, func(t *testing.T) {
			result := newNativeResult(time.UTC)
			var block proto.Block
			if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, proto.Alias(c.col, proto.ColumnType(c.ty))))), proto.Version, result); e != nil {
				t.Fatal(e)
			}
			for i, want := range []string{"0.000001", "-0.000001", "0.000000"} {
				if got := result.Row(i)[0]; got != want {
					t.Fatal(i, got, want)
				}
			}
			if result.Columns[0].TypeHint == nil || *result.Columns[0].TypeHint != c.ty {
				t.Fatal("wire type metadata changed", result.Columns)
			}
		})
	}
}

func TestApprovedVariantNativeChildrenKeepDecimalScaleAndMapDuplicates(t *testing.T) {
	var p proto.Buffer
	p.PutUInt64(0) // Variant discriminator serialization version.
	p.PutUInt8(0)  // The Map child, rather than the String child.
	p.PutUInt64(2)
	p.PutString("k")
	p.PutString("k")
	p.PutInt64(1)
	p.PutInt64(-1)
	got := approvedTypeDecode(t, "Variant(Map(String, Decimal(18,6)), String)", p.Buf)
	want := []any{[]any{"k", "0.000001"}, []any{"k", "-0.000001"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
}
