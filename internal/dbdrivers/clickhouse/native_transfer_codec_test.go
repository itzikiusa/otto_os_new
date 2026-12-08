package clickhouse

import (
	"bytes"
	"github.com/ClickHouse/ch-go/proto"
	"testing"
)

func bulkRoundTrip(t *testing.T, in proto.Input, rows int, decoder *nativeBulkResult) NativeBlock {
	t.Helper()
	var before proto.Buffer
	source := proto.Block{Rows: rows, Columns: len(in)}
	if e := source.EncodeBlock(&before, proto.Version, in); e != nil {
		t.Fatal(e)
	}
	if decoder == nil {
		decoder = newNativeBulkResult()
	}
	var header proto.Block
	if e := header.DecodeBlock(proto.NewReader(bytes.NewReader(before.Buf)), proto.Version, decoder); e != nil {
		t.Fatal(e)
	}
	got := decoder.Block()
	if got.Rows != rows || len(got.Columns) != len(in) {
		t.Fatal("block shape changed")
	}
	var after proto.Buffer
	if e := header.EncodeBlock(&after, proto.Version, got.Columns); e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(before.Buf, after.Buf) {
		t.Fatalf("typed native block bytes changed\n%x\n%x", before.Buf, after.Buf)
	}
	return got
}
func TestNativeTransferTypedDecimalsRawDatesAndBinaryRoundTrip(t *testing.T) {
	a := proto.ColDecimal32{1, -1}
	b := proto.ColDecimal64{1, -1}
	c := proto.ColDecimal128{{Low: 1}, {Low: ^uint64(0), High: ^uint64(0)}}
	d := proto.ColDecimal256{{Low: proto.UInt128{Low: 1}}, {Low: proto.UInt128{Low: ^uint64(0), High: ^uint64(0)}, High: proto.UInt128{Low: ^uint64(0), High: ^uint64(0)}}}
	dates := proto.ColInt64{10413791999999999, -1}
	strings := new(proto.ColStr)
	strings.AppendBytes([]byte{0xff, 0, 0xfe})
	strings.AppendBytes([]byte{0, 1, 2})
	in := proto.Input{{Name: "d32", Data: proto.Alias(&a, "Decimal(9,9)")}, {Name: "amount", Data: proto.Alias(&b, "Decimal(18,6)")}, {Name: "d128", Data: proto.Alias(&c, "Decimal(38,38)")}, {Name: "d256", Data: proto.Alias(&d, "Decimal(76,76)")}, {Name: "date", Data: proto.Alias(&dates, "DateTime64(6, 'Asia/Kathmandu')")}, {Name: "bytes", Data: strings}}
	out := bulkRoundTrip(t, in, 2, nil)
	if got := out.Columns[1].Data.(*NativeColumn).Values.(*proto.ColDecimal64); (*got)[0] != 1 || (*got)[1] != -1 {
		t.Fatal("decimal coefficients converted")
	}
	if got := out.Columns[4].Data.(*NativeColumn).Values.(*proto.ColInt64); (*got)[0] != 10413791999999999 || (*got)[1] != -1 {
		t.Fatal("raw ticks changed")
	}
}
func TestNativeTransferRecursiveContainersKeepOffsetsNullsAndDuplicateMapKeys(t *testing.T) {
	var p proto.Buffer
	p.PutUInt64(2)
	p.PutString("k")
	p.PutString("k")
	p.PutUInt64(1)
	p.PutUInt64(3)
	p.PutUInt8(1)
	p.PutUInt8(0)
	p.PutUInt8(0)
	p.PutInt64(0)
	p.PutInt64(-1)
	p.PutInt64(1000001)
	in := proto.Input{{Name: "map", Data: rawNativeInput{ty: "Map(String, Array(Nullable(Decimal(18,6))))", rows: 1, data: p.Buf}}}
	out := bulkRoundTrip(t, in, 1, nil)
	root := out.Columns[0].Data.(*NativeColumn)
	if root.Offsets[0] != 2 || root.Children[0].Values.(*proto.ColStr).Rows() != 2 {
		t.Fatal("duplicate map wire data flattened")
	}
}
func TestNativeTransferLowCardinalityGlobalDictionaryAcrossBlocks(t *testing.T) {
	decoder := newNativeBulkResult()
	var first proto.Buffer
	first.PutUInt64(0x500)
	first.PutUInt64(2)
	first.PutString("zero")
	first.PutString("one")
	first.PutUInt64(1)
	first.PutUInt8(1)
	var second proto.Buffer
	second.PutUInt64(0x100)
	second.PutUInt64(1)
	second.PutUInt8(0)
	for _, body := range [][]byte{first.Buf, second.Buf} {
		bulkRoundTrip(t, proto.Input{{Name: "lc", Data: rawNativeInput{ty: "LowCardinality(String)", rows: 1, state: func(b *proto.Buffer) { b.PutUInt64(1) }, data: body}}}, 1, decoder)
	}
}
func TestNativeTransferVariantDynamicAndJSONKeepPhysicalPayloads(t *testing.T) {
	for _, kind := range []string{"Variant", "Dynamic", "JSON"} {
		var p proto.Buffer
		var ty proto.ColumnType
		switch kind {
		case "Variant":
			ty = "Variant(Decimal(18,6), String)"
			p.PutUInt64(0)
			p.PutUInt8(0)
			p.PutInt64(-1)
		case "Dynamic":
			ty = "Dynamic"
			p.PutUInt64(3)
			p.PutUVarInt(1)
			p.PutString("Decimal(18,6)")
			p.PutUInt8(0)
			p.PutInt64(-1)
		case "JSON":
			ty = "JSON(a Decimal(18,6))"
			p.PutUInt64(3)
			p.PutUVarInt(0)
			p.PutInt64(-1)
		}
		t.Run(kind, func(t *testing.T) {
			bulkRoundTrip(t, proto.Input{{Name: "v", Data: rawNativeInput{ty: ty, rows: 1, data: p.Buf}}}, 1, nil)
		})
	}
}
func TestNativeTransferSchemaCannotChangeSilently(t *testing.T) {
	d := newNativeBulkResult()
	v := proto.ColInt64{1}
	bulkRoundTrip(t, proto.Input{{Name: "v", Data: &v}}, 1, d)
	var b proto.Buffer
	u := proto.ColUInt64{1}
	if e := (proto.Block{Columns: 1, Rows: 1}).EncodeBlock(&b, proto.Version, proto.Input{{Name: "v", Data: &u}}); e != nil {
		t.Fatal(e)
	}
	var header proto.Block
	if e := header.DecodeBlock(proto.NewReader(bytes.NewReader(b.Buf)), proto.Version, d); e == nil {
		t.Fatal("schema changed without refusal")
	}
}

func TestNativeTransferLCSegmentsAllKeyWidthsAndNullable(t *testing.T) {
	for _, width := range []uint64{0, 1, 2, 3} {
		var p proto.Buffer
		for _, coefficient := range []int64{1, -1} {
			p.PutUInt64(0x600 | width)
			p.PutUInt64(2)
			p.PutInt64(0)
			p.PutInt64(coefficient)
			p.PutUInt64(1)
			switch width {
			case 0:
				p.PutUInt8(1)
			case 1:
				p.PutUInt16(1)
			case 2:
				p.PutUInt32(1)
			case 3:
				p.PutUInt64(1)
			}
		}
		bulkRoundTrip(t, proto.Input{{Name: "v", Data: rawNativeInput{ty: "LowCardinality(Nullable(Decimal(18,6)))", rows: 2, state: func(b *proto.Buffer) { b.PutUInt64(1) }, data: p.Buf}}}, 2, nil)
	}
}
func TestNativeTransferZeroRowSchemaAndLateHeaderChange(t *testing.T) {
	d := newNativeBulkResult()
	v := new(proto.ColDecimal64)
	bulkRoundTrip(t, proto.Input{{Name: "amount", Data: proto.Alias(v, "Decimal(18,6)")}}, 0, d)
	v.Append(1)
	bulkRoundTrip(t, proto.Input{{Name: "amount", Data: proto.Alias(v, "Decimal(18,6)")}}, 1, d)
	var b proto.Buffer
	if e := (proto.Block{Columns: 1, Rows: 0}).EncodeBlock(&b, proto.Version, proto.Input{{Name: "renamed", Data: proto.Alias(new(proto.ColDecimal64), "Decimal(18,6)")}}); e != nil {
		t.Fatal(e)
	}
	var header proto.Block
	if e := header.DecodeBlock(proto.NewReader(bytes.NewReader(b.Buf)), proto.Version, d); e == nil {
		t.Fatal("zero-row metadata changed schema")
	}
}

func TestNativeTransferHundredThousandRowsRemainTypedAndByteExact(t *testing.T) {
	const rows = 100000
	a, b := make(proto.ColDecimal32, rows), make(proto.ColDecimal64, rows)
	c, d := make(proto.ColDecimal128, rows), make(proto.ColDecimal256, rows)
	ticks := make(proto.ColInt64, rows)
	for i := range rows {
		a[i] = proto.Decimal32(i%3 - 1)
		b[i] = proto.Decimal64(i%3 - 1)
		if i%2 == 0 {
			c[i] = proto.Decimal128{Low: 1}
			d[i] = proto.Decimal256{Low: proto.UInt128{Low: 1}}
		} else {
			c[i] = proto.Decimal128{Low: ^uint64(0), High: ^uint64(0)}
			d[i] = proto.Decimal256{Low: proto.UInt128{Low: ^uint64(0), High: ^uint64(0)}, High: proto.UInt128{Low: ^uint64(0), High: ^uint64(0)}}
		}
		ticks[i] = 10413791999999999 - int64(i)
	}
	out := bulkRoundTrip(t, proto.Input{{Name: "a", Data: proto.Alias(&a, "Decimal(9,9)")}, {Name: "b", Data: proto.Alias(&b, "Decimal(18,6)")}, {Name: "c", Data: proto.Alias(&c, "Decimal(38,38)")}, {Name: "d", Data: proto.Alias(&d, "Decimal(76,76)")}, {Name: "at", Data: proto.Alias(&ticks, "DateTime64(6, 'UTC')")}}, rows, nil)
	if out.Columns[4].Data.(*NativeColumn).Values.(*proto.ColInt64).Rows() != rows {
		t.Fatal("typed ticks were row-materialized")
	}
}
