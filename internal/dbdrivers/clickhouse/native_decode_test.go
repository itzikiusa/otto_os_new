package clickhouse

import (
	"bytes"
	"fmt"
	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/shopspring/decimal"
	"math/big"
	"reflect"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
)

func encodedNativeBlock(t *testing.T, input proto.ColInput) []byte {
	t.Helper()
	var buffer proto.Buffer
	b := proto.Block{Columns: 1, Rows: input.Rows()}
	if e := b.EncodeBlock(&buffer, proto.Version, []proto.InputColumn{{Name: "value", Data: input}}); e != nil {
		t.Fatal(e)
	}
	return buffer.Buf
}
func TestEncodedNativeNestedContainersRetainDuplicateMapPairs(t *testing.T) {
	inner := proto.NewMap[string, uint64](new(proto.ColStr), new(proto.ColUInt64))
	inner.AppendKV([]proto.KV[string, uint64]{{Key: "k", Value: 1}, {Key: "k", Value: 2}})
	inner.AppendKV([]proto.KV[string, uint64]{{Key: "k", Value: 3}})
	keys := new(proto.ColStr)
	keys.AppendArr([]string{"x", "x"})
	outer := proto.NewMap[string, map[string]uint64](keys, inner)
	outer.Offsets.Append(2)
	array := proto.NewArray[map[string]map[string]uint64](outer)
	array.Offsets.Append(1)
	result := newNativeResult(time.UTC)
	reader := proto.NewReader(bytes.NewReader(encodedNativeBlock(t, array)))
	var block proto.Block
	if e := block.DecodeBlock(reader, proto.Version, result); e != nil {
		t.Fatal(e)
	}
	pairs := []any{[]any{"x", []any{[]any{"k", "1"}, []any{"k", "2"}}}, []any{"x", []any{[]any{"k", "3"}}}}
	want := []any{[]any{pairs}}
	if got := result.Row(0); !reflect.DeepEqual(got, want) {
		t.Fatalf("nested duplicates lost: %#v want %#v", got, want)
	}
	if len(result.Columns) != 1 || result.Columns[0].Name != "value" || result.Columns[0].TypeHint == nil || *result.Columns[0].TypeHint != string(array.Type()) {
		t.Fatal(result.Columns)
	}
}
func TestEncodedNativeTupleNullableAndLowCardinality(t *testing.T) {
	low := proto.NewLowCardinality[string](new(proto.ColStr))
	low.AppendArr([]string{"same", "same"})
	nullable := proto.NewColNullable[string](new(proto.ColStr))
	nullable.Append(proto.Null[string]())
	nullable.Append(proto.NewNullable("present"))
	tuple := proto.ColTuple{low, nullable}
	result := newNativeResult(time.UTC)
	var block proto.Block
	if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, tuple))), proto.Version, result); e != nil {
		t.Fatal(e)
	}
	for i, want := range [][]any{{[]any{"same", nil}}, {[]any{"same", "present"}}} {
		if got := result.Row(i); !reflect.DeepEqual(got, want) {
			t.Fatal(i, got, want)
		}
	}
}
func TestEncodedNativeMapLowCardinalityValues(t *testing.T) {
	low := proto.NewLowCardinality[string](new(proto.ColStr))
	low.AppendArr([]string{"first", "second"})
	keys := new(proto.ColStr)
	keys.AppendArr([]string{"duplicate", "duplicate"})
	maps := proto.NewMap[string, string](keys, low)
	maps.Offsets.Append(2)
	result := newNativeResult(time.UTC)
	var block proto.Block
	if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, maps))), proto.Version, result); e != nil {
		t.Fatal(e)
	}
	want := []any{[]any{[]any{"duplicate", "first"}, []any{"duplicate", "second"}}}
	if got := result.Row(0); !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
}

type rawNativeInput struct {
	ty    proto.ColumnType
	rows  int
	state func(*proto.Buffer)
	data  []byte
}

func (c rawNativeInput) Type() proto.ColumnType { return c.ty }
func (c rawNativeInput) Rows() int              { return c.rows }
func (c rawNativeInput) EncodeState(b *proto.Buffer) {
	if c.state != nil {
		c.state(b)
	}
}
func (c rawNativeInput) EncodeColumn(b *proto.Buffer) { b.Buf = append(b.Buf, c.data...) }
func (c rawNativeInput) WriteColumn(w *proto.Writer)  { w.ChainBuffer(c.EncodeColumn) }
func TestEncodedNativeLowCardinalityNestedMapKeepsPairs(t *testing.T) {
	dict := proto.NewMap[string, uint64](new(proto.ColStr), new(proto.ColUInt64))
	dict.AppendKV([]proto.KV[string, uint64]{{Key: "same", Value: 1}, {Key: "same", Value: 2}})
	var payload proto.Buffer
	payload.PutUInt64(0x600)
	payload.PutUInt64(1)
	dict.EncodeColumn(&payload)
	payload.PutUInt64(1)
	payload.PutUInt8(0)
	input := rawNativeInput{ty: "LowCardinality(Map(String, UInt64))", rows: 1, state: func(b *proto.Buffer) { b.PutUInt64(1) }, data: payload.Buf}
	result := newNativeResult(time.UTC)
	var block proto.Block
	if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, input))), proto.Version, result); e != nil {
		t.Fatal(e)
	}
	want := []any{[]any{[]any{"same", "1"}, []any{"same", "2"}}}
	if got := result.Row(0); !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
}

type scalarNativeInput struct{ column column.Interface }

func (c scalarNativeInput) Type() proto.ColumnType       { return proto.ColumnType(c.column.Type()) }
func (c scalarNativeInput) Rows() int                    { return c.column.Rows() }
func (c scalarNativeInput) EncodeColumn(b *proto.Buffer) { c.column.Encode(b) }
func (c scalarNativeInput) WriteColumn(w *proto.Writer)  { w.ChainBuffer(c.EncodeColumn) }
func (c scalarNativeInput) EncodeState(b *proto.Buffer) {
	if custom, ok := c.column.(column.CustomSerialization); ok {
		if e := custom.WriteStatePrefix(b); e != nil {
			panic(e)
		}
	}
}
func TestEncodedNativeLowCardinalityNullableDictionary(t *testing.T) {
	col, e := column.Type("LowCardinality(Nullable(String))").Column("value", &column.ServerContext{Revision: proto.Version, Timezone: time.UTC})
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []any{nil, "present", nil} {
		if e := col.AppendRow(v); e != nil {
			t.Fatal(e)
		}
	}
	result := newNativeResult(time.UTC)
	var block proto.Block
	if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, scalarNativeInput{col}))), proto.Version, result); e != nil {
		t.Fatal(e)
	}
	for i, want := range [][]any{{nil}, {"present"}, {nil}} {
		if got := result.Row(i); !reflect.DeepEqual(got, want) {
			t.Fatal(i, got, want)
		}
	}
}
func TestEncodedNativeWideIntegerAndDecimalSourceRepresentations(t *testing.T) {
	for _, c := range []struct {
		ty    string
		value any
		want  any
	}{
		{"Int128", big.NewInt(42), "42"}, {"Int256", big.NewInt(42), "42::Int256"}, {"UInt256", big.NewInt(42), "42::UInt256"},
		{"Decimal(9, 2)", decimal.RequireFromString("12.00"), "12.00"},
		// Explicit user-approved correction; the frozen source Display bug
		// returned "1". This is not claimed as assertion-equivalent parity.
		{"Decimal(9, 2)", decimal.RequireFromString("0.01"), "0.01"},
	} {
		t.Run(c.ty+"/"+fmt.Sprint(c.value), func(t *testing.T) {
			col, e := column.Type(c.ty).Column("value", &column.ServerContext{Revision: proto.Version, Timezone: time.UTC})
			if e != nil {
				t.Fatal(e)
			}
			if e = col.AppendRow(c.value); e != nil {
				t.Fatal(e)
			}
			result := newNativeResult(time.UTC)
			var block proto.Block
			if e = block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, scalarNativeInput{col}))), proto.Version, result); e != nil {
				t.Fatal(e)
			}
			if got := result.Row(0); !reflect.DeepEqual(got, []any{c.want}) {
				t.Fatal(got, c.want)
			}
		})
	}
}

func TestEncodedNativeGeoKeepsSourceDebugStrings(t *testing.T) {
	for _, c := range []struct {
		ty    string
		depth int
		want  string
	}{{"Point", 0, "Point([1.0, 2.5])"}, {"Ring", 1, "Ring([Point([1.0, 2.5])])"}, {"Polygon", 2, "Polygon([Ring([Point([1.0, 2.5])])])"}, {"MultiPolygon", 3, "MultiPolygon([Polygon([Ring([Point([1.0, 2.5])])])])"}} {
		t.Run(c.ty, func(t *testing.T) {
			var payload proto.Buffer
			for i := 0; i < c.depth; i++ {
				payload.PutUInt64(1)
			}
			payload.PutFloat64(1)
			payload.PutFloat64(2.5)
			input := rawNativeInput{ty: proto.ColumnType(c.ty), rows: 1, data: payload.Buf}
			result := newNativeResult(time.UTC)
			var block proto.Block
			if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, input))), proto.Version, result); e != nil {
				t.Fatal(e)
			}
			if got := result.Row(0)[0]; got != c.want {
				t.Fatalf("geo wire shape differs: %#v want %s", got, c.want)
			}
		})
	}
}

func TestNativeLowCardinalityAllSourceDictionaryModesAndSegments(t *testing.T) {
	dictionary := func(b *proto.Buffer, values ...string) {
		b.PutUInt64(uint64(len(values)))
		column := new(proto.ColStr)
		column.AppendArr(values)
		column.EncodeColumn(b)
	}
	for _, c := range []struct {
		name, ty string
		encode   func(*proto.Buffer)
		want     []any
	}{
		{"global", "LowCardinality(String)", func(b *proto.Buffer) { b.PutUInt64(0x500); dictionary(b, "kept"); b.PutUInt64(1); b.PutUInt8(0) }, []any{"kept"}},
		{"combined", "LowCardinality(String)", func(b *proto.Buffer) {
			b.PutUInt64(0x700)
			dictionary(b, "global0", "global1")
			dictionary(b, "extra")
			b.PutUInt64(3)
			b.PutUInt8(0)
			b.PutUInt8(1)
			b.PutUInt8(2)
		}, []any{"extra", "global0", "global1"}},
		{"segmented-global-reuse", "LowCardinality(String)", func(b *proto.Buffer) {
			b.PutUInt64(0x500)
			dictionary(b, "kept")
			b.PutUInt64(1)
			b.PutUInt8(0)
			b.PutUInt64(0x100)
			b.PutUInt64(1)
			b.PutUInt8(0)
		}, []any{"kept", "kept"}},
		{"segmented-global-update", "LowCardinality(String)", func(b *proto.Buffer) {
			b.PutUInt64(0x500)
			dictionary(b, "first")
			b.PutUInt64(1)
			b.PutUInt8(0)
			b.PutUInt64(0x500)
			dictionary(b, "second")
			b.PutUInt64(1)
			b.PutUInt8(0)
		}, []any{"first", "second"}},
		{"nullable-combined", "LowCardinality(Nullable(String))", func(b *proto.Buffer) {
			b.PutUInt64(0x700)
			dictionary(b, "global")
			dictionary(b, "default", "extra")
			b.PutUInt64(3)
			b.PutUInt8(0)
			b.PutUInt8(1)
			b.PutUInt8(2)
		}, []any{nil, "extra", "global"}},
		// Source global-only mode does not apply the nullable-zero special case.
		{"nullable-global-source-quirk", "LowCardinality(Nullable(String))", func(b *proto.Buffer) { b.PutUInt64(0x500); dictionary(b, "global"); b.PutUInt64(1); b.PutUInt8(0) }, []any{"global"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var payload proto.Buffer
			c.encode(&payload)
			input := rawNativeInput{ty: proto.ColumnType(c.ty), rows: len(c.want), state: func(b *proto.Buffer) { b.PutUInt64(1) }, data: payload.Buf}
			result := newNativeResult(time.UTC)
			var block proto.Block
			if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, input))), proto.Version, result); e != nil {
				t.Fatal(e)
			}
			for i, want := range c.want {
				if got := result.Row(i)[0]; !reflect.DeepEqual(got, want) {
					t.Fatal(i, got, want)
				}
			}
		})
	}
}
