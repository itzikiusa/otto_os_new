package clickhouse

import (
	"bytes"
	"context"
	"errors"
	"github.com/ClickHouse/ch-go/proto"
	"io"
	"testing"
)

func fileLimits() NativeFileLimits {
	return NativeFileLimits{MaxColumns: 16, MaxRowsPerBlock: 1000, MaxElements: 10000, MaxAllocationBytes: 1 << 20, MaxBytes: 4 << 20}
}
func manualNativeFile() []byte {
	var b proto.Buffer
	b.PutUVarInt(2)
	b.PutUVarInt(2)
	b.PutString("z")
	b.PutString("Int64")
	b.PutInt64(-1)
	b.PutInt64(9007199254740993)
	b.PutString("amount")
	b.PutString("Decimal(18,6)")
	b.PutInt64(1)
	b.PutInt64(-1)
	return b.Buf
}
func TestNativeFileIndependentRawHeaderOrderDecimalAndRoundTrip(t *testing.T) {
	raw := manualNativeFile()
	d, e := NewNativeFileDecoder(bytes.NewReader(raw), fileLimits())
	if e != nil {
		t.Fatal(e)
	}
	b, e := d.Next(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if b.Rows != 2 || len(b.Columns) != 2 || b.Columns[0].Name != "z" || b.Columns[1].Name != "amount" || b.Columns[1].Data.Type() != "Decimal(18,6)" {
		t.Fatal(b)
	}
	n := b.Columns[0].Data.(*NativeColumn).Values.(*proto.ColInt64)
	a := b.Columns[1].Data.(*NativeColumn).Values.(*proto.ColDecimal64)
	if (*n)[0] != -1 || (*n)[1] != 9007199254740993 || (*a)[0] != 1 || (*a)[1] != -1 {
		t.Fatal(n, a)
	}
	var out bytes.Buffer
	enc, e := NewNativeFileEncoder(&out, fileLimits())
	if e != nil {
		t.Fatal(e)
	}
	if e = enc.Write(context.Background(), b); e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(raw, out.Bytes()) {
		t.Fatal("file framing or coefficients changed")
	}
	if _, e = d.Next(context.Background()); !errors.Is(e, io.EOF) {
		t.Fatal(e)
	}
}
func TestNativeFileTruncatedCountsAndHeaderBounds(t *testing.T) {
	raw := manualNativeFile()
	for cut := 1; cut < len(raw); cut++ {
		d, e := NewNativeFileDecoder(bytes.NewReader(raw[:cut]), fileLimits())
		if e != nil {
			t.Fatal(e)
		}
		if _, e = d.Next(context.Background()); e == nil || errors.Is(e, io.EOF) {
			t.Fatalf("truncation%d reported completion %v", cut, e)
		}
	}
	d, e := NewNativeFileDecoder(bytes.NewReader(nil), fileLimits())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = d.Next(context.Background()); !errors.Is(e, io.EOF) {
		t.Fatal(e)
	}
	for _, kind := range []string{"columns", "rows", "name", "offset"} {
		var b proto.Buffer
		columns, rows := uint64(1), uint64(1)
		if kind == "columns" {
			columns = 100000
		}
		if kind == "rows" {
			rows = 1 << 30
		}
		b.PutUVarInt(columns)
		b.PutUVarInt(rows)
		if kind == "name" {
			b.PutUVarInt(1 << 40)
		} else if kind == "offset" {
			b.PutString("x")
			b.PutString("Array(Int64)")
			b.PutUInt64(1 << 40)
		}
		d, e = NewNativeFileDecoder(bytes.NewReader(b.Buf), fileLimits())
		if e != nil {
			t.Fatal(e)
		}
		if _, e = d.Next(context.Background()); e == nil {
			t.Fatal("malformed budget accepted", kind)
		}
	}
}

type nativeFilePanicReader struct{}

func (nativeFilePanicReader) Read([]byte) (int, error) { panic("pre-canceled file must not read") }
func TestNativeFileCancellationSchemaValidationAndUnknownCodecBeforeWrites(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d, e := NewNativeFileDecoder(nativeFilePanicReader{}, fileLimits())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = d.Next(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, ty := range []proto.ColumnType{"AggregateFunction(sum, Decimal(18,6))", "FixedString(1099511627776)"} {
		var out bytes.Buffer
		enc, e := NewNativeFileEncoder(&out, fileLimits())
		if e != nil {
			t.Fatal(e)
		}
		empty := new(proto.ColStr)
		e = enc.Write(context.Background(), NativeBlock{Rows: 0, Columns: proto.Input{{Name: "x", Data: proto.Alias(empty, ty)}}})
		if e == nil || out.Len() != 0 {
			t.Fatal("unknown/unsafe codec published bytes", ty, e, out.Len())
		}
	}
	var out bytes.Buffer
	enc, e := NewNativeFileEncoder(&out, fileLimits())
	if e != nil {
		t.Fatal(e)
	}
	v := proto.ColInt64{1}
	if e = enc.Write(context.Background(), NativeBlock{Rows: 1, Columns: proto.Input{{Name: "a", Data: &v}}}); e != nil {
		t.Fatal(e)
	}
	before := out.Len()
	if e = enc.Write(context.Background(), NativeBlock{Rows: 1, Columns: proto.Input{{Name: "b", Data: &v}}}); e == nil || out.Len() != before {
		t.Fatal("schema changed after publication", e)
	}
}

func TestNativeFileReaderAllocationLimitIsOptIn(t *testing.T) {
	var b proto.Buffer
	b.PutString(string(bytes.Repeat([]byte{'x'}, 64)))
	for _, enabled := range []bool{false, true} {
		r := proto.NewReader(bytes.NewReader(b.Buf))
		if enabled {
			r.SetAllocationLimit(32)
		}
		value, err := r.Str()
		if enabled {
			if err == nil {
				t.Fatal("explicit string allocation limit ignored")
			}
		} else if err != nil || len(value) != 64 {
			t.Fatal("default query reader behavior changed", value, err)
		}
	}
	r := proto.NewReader(bytes.NewReader(b.Buf))
	r.SetAllocationLimit(32)
	r.SetAllocationLimit(0)
	if value, err := r.Str(); err != nil || len(value) != 64 {
		t.Fatal("zero did not restore unlimited default", value, err)
	}
}

func TestNativeFileByteBudgetRejectsBeforeReturningBlock(t *testing.T) {
	raw := manualNativeFile()
	limits := fileLimits()
	limits.MaxBytes = int64(len(raw) - 1)
	d, err := NewNativeFileDecoder(bytes.NewReader(raw), limits)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Next(context.Background()); err == nil || errors.Is(err, io.EOF) {
		t.Fatal("byte-limited partial block returned completion", err)
	}
}

func TestNativeFileMaxInt64ByteBudgetDoesNotOverflow(t *testing.T) {
	limits := fileLimits()
	limits.MaxBytes = int64(^uint64(0) >> 1)
	d, err := NewNativeFileDecoder(bytes.NewReader(manualNativeFile()), limits)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
}
