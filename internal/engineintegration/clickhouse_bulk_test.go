//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
	"otto/internal/dbdrivers/clickhouse"
)

// This is an independently encoded fixture column, not a second bulk decoder.
// It also owns copies of exported physical buffers past the callback lease.
type interopBulkWire struct {
	ty          proto.ColumnType
	rows        int
	state, data []byte
}

func (c interopBulkWire) Type() proto.ColumnType       { return c.ty }
func (c interopBulkWire) Rows() int                    { return c.rows }
func (c interopBulkWire) EncodeState(b *proto.Buffer)  { b.PutRaw(c.state) }
func (c interopBulkWire) EncodeColumn(b *proto.Buffer) { b.PutRaw(c.data) }
func (c interopBulkWire) WriteColumn(w *proto.Writer)  { w.ChainBuffer(c.EncodeColumn) }

var interopBulkNames = []string{"n", "d32", "amount", "d128", "d256", "at", "raw", "nested", "lc", "ordered"}
var interopBulkTypes = []string{"UInt64", "Decimal(9,4)", "Decimal(18,6)", "Decimal(38,18)", "Decimal(76,38)", "DateTime64(6,'UTC')", "Nullable(String)", "Array(Nullable(Decimal(18,6)))", "LowCardinality(String)", "Map(String,Int64)"}

func interopBulkTicks() int64 {
	// Unix seconds remain exact beyond 2262; UnixNano is deliberately absent.
	return time.Date(2299, 1, 1, 0, 0, 0, 0, time.UTC).Unix() * 1000000
}

func interopBulkBlock(start, rows int) clickhouse.NativeBlock {
	n := make(proto.ColUInt64, rows)
	d32, amount := make(proto.ColDecimal32, rows), make(proto.ColDecimal64, rows)
	d128, d256 := make(proto.ColDecimal128, rows), make(proto.ColDecimal256, rows)
	at := make(proto.ColInt64, rows)
	raw := proto.NewColNullable[string](new(proto.ColStr))
	nestedValues := proto.NewColNullable[proto.Decimal64](new(proto.ColDecimal64))
	nested := proto.NewArray[proto.Nullable[proto.Decimal64]](nestedValues)
	lc := proto.NewLowCardinality[string](new(proto.ColStr))
	var ordered proto.Buffer
	for i := range rows {
		ordered.PutUInt64(uint64(2 * (i + 1)))
	}
	for range rows {
		ordered.PutString("k")
		ordered.PutString("k")
	}
	for range rows {
		ordered.PutInt64(-1)
		ordered.PutInt64(9007199254740993)
	}
	for i := range rows {
		global, coefficient := start+i, (start+i)%3-1
		n[i], d32[i], amount[i] = uint64(global), proto.Decimal32(coefficient), proto.Decimal64(coefficient)
		d128[i] = proto.Decimal128(proto.Int128FromInt(coefficient))
		d256[i] = proto.Decimal256(proto.Int256FromInt(coefficient))
		at[i] = interopBulkTicks() + int64(global)
		if global%4 == 0 {
			raw.Append(proto.Null[string]())
		} else {
			raw.Append(proto.NewNullable(string([]byte{0xff, 0, 1})))
		}
		nested.Append([]proto.Nullable[proto.Decimal64]{proto.Null[proto.Decimal64](), proto.NewNullable(proto.Decimal64(-1)), proto.NewNullable(proto.Decimal64(1))})
		if global%2 == 0 {
			lc.Append("alpha")
		} else {
			lc.Append("β")
		}
	}
	return clickhouse.NativeBlock{Rows: rows, Columns: proto.Input{
		{Name: "n", Data: &n},
		{Name: "d32", Data: proto.Alias(&d32, proto.ColumnType(interopBulkTypes[1]))},
		{Name: "amount", Data: proto.Alias(&amount, proto.ColumnType(interopBulkTypes[2]))},
		{Name: "d128", Data: proto.Alias(&d128, proto.ColumnType(interopBulkTypes[3]))},
		{Name: "d256", Data: proto.Alias(&d256, proto.ColumnType(interopBulkTypes[4]))},
		{Name: "at", Data: proto.Alias(&at, proto.ColumnType(interopBulkTypes[5]))},
		{Name: "raw", Data: raw},
		{Name: "nested", Data: proto.Alias(nested, proto.ColumnType(interopBulkTypes[7]))},
		{Name: "lc", Data: lc},
		{Name: "ordered", Data: interopBulkWire{ty: proto.ColumnType(interopBulkTypes[9]), rows: rows, data: ordered.Buf}},
	}}
}

func interopBulkCreate(t *testing.T, f *interopFixture, table string) {
	t.Helper()
	columns := make([]string, len(interopBulkNames))
	for i, name := range interopBulkNames {
		columns[i] = "`" + name + "` " + interopBulkTypes[i]
	}
	f.post(t, "CREATE TABLE "+tableName(f.owner.Database, table)+" ("+strings.Join(columns, ",")+") ENGINE=Memory", nil)
}

func interopBulkOracle(t *testing.T, f *interopFixture, table string) {
	t.Helper()
	qualified := tableName(f.owner.Database, table)
	sql := "SELECT count(),toString(sum(d32)),toString(sum(amount)),toString(sum(d128)),toString(sum(d256))," +
		"toString(min(at)),toString(max(at)),countIf(isNull(raw)),countIf(hex(ifNull(raw,''))='FF0001')," +
		"sum(length(nested)),countIf(isNull(nested[1])),countIf(nested[2]=-0.000001 AND nested[3]=0.000001)," +
		"countIf(lc='alpha'),countIf(lc='β'),countIf(length(mapKeys(ordered))=2 AND mapKeys(ordered)[1]='k' AND mapKeys(ordered)[2]='k' AND mapValues(ordered)[1]=-1 AND mapValues(ordered)[2]=9007199254740993) FROM " + qualified + " FORMAT TabSeparated"
	got := strings.TrimSuffix(string(f.post(t, sql, nil)), "\n")
	want := strings.Join([]string{"100000", "-0.0001", "-0.000001", "-0.000000000000000001", "-0." + strings.Repeat("0", 37) + "1", "2299-01-01 00:00:00.000000", "2299-01-01 00:00:00.099999", "25000", "75000", "300000", "100000", "100000", "50000", "50000", "100000"}, "\t")
	if got != want {
		t.Fatalf("independent server aggregate mismatch\ngot %q\nwant %q", got, want)
	}
	// Counts alone allow a dictionary/index permutation to exchange alpha
	// and beta while preserving both totals. Bind each value to its row ID.
	relation := f.post(t, "SELECT countIf((n%2=0 AND lc='alpha') OR (n%2=1 AND lc='β')) FROM "+qualified+" FORMAT TabSeparated", nil)
	if string(relation) != "100000\n" {
		t.Fatalf("independent server row-ID/LC relation changed: %q", relation)
	}
	schema := f.post(t, "SELECT name,type FROM system.columns WHERE database='"+f.owner.Database+"' AND table='"+table+"' ORDER BY position FORMAT TabSeparatedRaw", nil)
	lines := strings.Split(strings.TrimSuffix(string(schema), "\n"), "\n")
	if len(lines) != len(interopBulkNames) {
		t.Fatalf("server schema: %s", schema)
	}
	for i, line := range lines {
		want := interopBulkNames[i] + "\t" + interopBulkTypes[i]
		if strings.ReplaceAll(line, " ", "") != want {
			t.Fatalf("server schema position %d: %q != %q", i, line, want)
		}
	}
}

func interopBulkInspect(block clickhouse.NativeBlock, next *int) error {
	if len(block.Columns) != len(interopBulkNames) {
		return fmt.Errorf("typed column count %d", len(block.Columns))
	}
	columns := make([]*clickhouse.NativeColumn, len(block.Columns))
	for i, column := range block.Columns {
		if column.Name != interopBulkNames[i] || strings.ReplaceAll(string(column.Data.Type()), " ", "") != interopBulkTypes[i] {
			return fmt.Errorf("typed schema position %d: %s %s", i, column.Name, column.Data.Type())
		}
		var ok bool
		columns[i], ok = column.Data.(*clickhouse.NativeColumn)
		if !ok {
			return fmt.Errorf("column %s lost physical tree", column.Name)
		}
	}
	n, ok := columns[0].Values.(*proto.ColUInt64)
	if !ok {
		return fmt.Errorf("n vector lost UInt64")
	}
	d32, ok := columns[1].Values.(*proto.ColDecimal32)
	if !ok {
		return fmt.Errorf("d32 vector lost coefficients")
	}
	amount, ok := columns[2].Values.(*proto.ColDecimal64)
	if !ok {
		return fmt.Errorf("amount vector lost coefficients")
	}
	d128, ok := columns[3].Values.(*proto.ColDecimal128)
	if !ok {
		return fmt.Errorf("d128 vector lost coefficients")
	}
	d256, ok := columns[4].Values.(*proto.ColDecimal256)
	if !ok {
		return fmt.Errorf("d256 vector lost coefficients")
	}
	at, ok := columns[5].Values.(*proto.ColInt64)
	if !ok {
		return fmt.Errorf("timestamp vector lost signed ticks")
	}
	raw := columns[6]
	rawValues, ok := raw.Children[0].Values.(*proto.ColStr)
	if !ok {
		return fmt.Errorf("binary vector lost bytes")
	}
	nested := columns[7]
	if len(nested.Children) != 1 || len(nested.Children[0].Children) != 1 {
		return fmt.Errorf("nested shape changed")
	}
	nestedValues, ok := nested.Children[0].Children[0].Values.(*proto.ColDecimal64)
	if !ok {
		return fmt.Errorf("nested decimal lost coefficients")
	}
	ordered := columns[9]
	keys, ok := ordered.Children[0].Values.(*proto.ColStr)
	if !ok {
		return fmt.Errorf("map key vector lost String")
	}
	values, ok := ordered.Children[1].Values.(*proto.ColInt64)
	if !ok {
		return fmt.Errorf("map value vector lost Int64")
	}
	for i := range block.Rows {
		global, coefficient := *next+i, (*next+i)%3-1
		if (*n)[i] != uint64(global) || (*d32)[i] != proto.Decimal32(coefficient) || (*amount)[i] != proto.Decimal64(coefficient) || (*d128)[i] != proto.Decimal128(proto.Int128FromInt(coefficient)) || (*d256)[i] != proto.Decimal256(proto.Int256FromInt(coefficient)) || (*at)[i] != interopBulkTicks()+int64(global) {
			return fmt.Errorf("typed numeric/timestamp mismatch at %d", global)
		}
		null := uint8(0)
		if global%4 == 0 {
			null = 1
		}
		if raw.Nulls[i] != null {
			return fmt.Errorf("null mask mismatch at %d", global)
		}
		if null == 0 {
			p := rawValues.Pos[i]
			if !bytes.Equal(rawValues.Buf[p.Start:p.End], []byte{0xff, 0, 1}) {
				return fmt.Errorf("binary bytes mismatch at %d", global)
			}
		}
		if nested.Offsets[i] != uint64(3*(i+1)) || nested.Children[0].Nulls[3*i] != 1 || (*nestedValues)[3*i+1] != -1 || (*nestedValues)[3*i+2] != 1 {
			return fmt.Errorf("nested offset/mask/coefficient mismatch at %d", global)
		}
		if ordered.Offsets[i] != uint64(2*(i+1)) || (*values)[2*i] != -1 || (*values)[2*i+1] != 9007199254740993 {
			return fmt.Errorf("map offsets/wide values mismatch at %d", global)
		}
		for _, j := range []int{2 * i, 2*i + 1} {
			p := keys.Pos[j]
			if !bytes.Equal(keys.Buf[p.Start:p.End], []byte("k")) {
				return fmt.Errorf("duplicate map key lost at %d", global)
			}
		}
	}
	if block.Rows > 0 && len(columns[8].DictionarySegments) == 0 {
		return fmt.Errorf("LC materialized away dictionary segments")
	}
	*next += block.Rows
	return nil
}

func TestClickHouseBulkNativeTyped100K(t *testing.T) {
	f := newInterop(t)
	const source, target = "bulk_native_source", "bulk_native_copy"
	interopBulkCreate(t, f, source)
	interopBulkCreate(t, f, target)
	produced := 0
	out, err := f.driver.NativeImportBlocks(context.Background(), f.config("native"), clickhouse.NativeImportRequest{Database: f.owner.Database, Table: source, QueryID: "bulk-native-100k-import"}, func(context.Context) (clickhouse.NativeBlock, error) {
		if produced == 100000 {
			return clickhouse.NativeBlock{}, io.EOF
		}
		block := interopBulkBlock(produced, 10000)
		produced += block.Rows
		return block, nil
	})
	if err != nil || out.Rows == nil || *out.Rows != 100000 || out.Bytes != nil || out.Completion != "native-end-of-stream" {
		t.Fatalf("typed import: %+v %v", out, err)
	}
	interopBulkOracle(t, f, source)
	next, blocks := 0, []clickhouse.NativeBlock{}
	out, err = f.driver.NativeExportBlocks(context.Background(), f.config("native"), clickhouse.NativeExportRequest{Database: f.owner.Database, Statement: "SELECT * FROM " + tableName(f.owner.Database, source) + " ORDER BY n", QueryID: "bulk-native-100k-export", Settings: map[string]string{"max_block_size": "10000"}}, func(_ context.Context, block clickhouse.NativeBlock) error {
		if err := interopBulkInspect(block, &next); err != nil {
			return err
		}
		copy := clickhouse.NativeBlock{Rows: block.Rows}
		for _, column := range block.Columns {
			var state, data proto.Buffer
			if encoder, ok := column.Data.(proto.StateEncoder); ok {
				encoder.EncodeState(&state)
			}
			column.Data.EncodeColumn(&data)
			copy.Columns = append(copy.Columns, proto.InputColumn{Name: column.Name, Data: interopBulkWire{ty: column.Data.Type(), rows: block.Rows, state: state.Buf, data: data.Buf}})
		}
		blocks = append(blocks, copy)
		return nil
	})
	if err != nil || next != 100000 || out.Rows == nil || *out.Rows != 100000 || out.Bytes != nil || out.Completion != "native-end-of-stream" {
		t.Fatalf("typed export rows=%d blocks=%d: %+v %v", next, len(blocks), out, err)
	}
	if len(blocks) < 2 {
		t.Fatal("100k export did not exercise multiple physical blocks")
	}
	i := 0
	out, err = f.driver.NativeImportBlocks(context.Background(), f.config("native"), clickhouse.NativeImportRequest{Database: f.owner.Database, Table: target, QueryID: "bulk-native-100k-physical-copy"}, func(context.Context) (clickhouse.NativeBlock, error) {
		if i == len(blocks) {
			return clickhouse.NativeBlock{}, io.EOF
		}
		block := blocks[i]
		i++
		return block, nil
	})
	if err != nil || out.Rows == nil || *out.Rows != 100000 || out.Completion != "native-end-of-stream" {
		t.Fatalf("physical export reimport: %+v %v", out, err)
	}
	interopBulkOracle(t, f, target)
	// Aggregates can hide compensating value changes, duplicate IDs, and row
	// permutations. Re-read the physical copy in exact ID order and apply the
	// original per-row coefficient/tick/null/binary/container assertions too.
	copiedNext, copiedBlocks := 0, 0
	out, err = f.driver.NativeExportBlocks(context.Background(), f.config("native"), clickhouse.NativeExportRequest{
		Database: f.owner.Database, Statement: "SELECT * FROM " + tableName(f.owner.Database, target) + " ORDER BY n",
		QueryID: "bulk-native-100k-verify-copy", Settings: map[string]string{"max_block_size": "10000"},
	}, func(_ context.Context, block clickhouse.NativeBlock) error {
		copiedBlocks++
		return interopBulkInspect(block, &copiedNext)
	})
	if err != nil || copiedNext != 100000 || out.Rows == nil || *out.Rows != 100000 || out.Bytes != nil || out.Completion != "native-end-of-stream" {
		t.Fatalf("ordered physical-copy verification rows=%d blocks=%d: %+v %v", copiedNext, copiedBlocks, out, err)
	}
	if copiedBlocks < 2 {
		t.Fatal("physical-copy verification did not exercise multiple blocks")
	}
}

func interopBulkGzip(t *testing.T, raw []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// RowBinary bytes are encoded independently of both native codecs and the
// server's exporter: UInt64, Decimal64 coefficient, then Nullable(String).
func interopBulkRowBinary() []byte {
	var b proto.Buffer
	b.PutUInt64(1)
	b.PutInt64(1)
	b.PutUInt8(0)
	b.PutString(string([]byte{0xff, 0, 1}))
	b.PutUInt64(2)
	b.PutInt64(-1)
	b.PutUInt8(1)
	b.PutUInt64(3)
	b.PutInt64(0)
	b.PutUInt8(0)
	b.PutString("")
	return b.Buf
}

func TestClickHouseBulkRawFormats(t *testing.T) {
	f := newInterop(t)
	for _, format := range []string{"CSV", "JSONEachRow", "RowBinary"} {
		for _, encoding := range []string{"identity", "gzip"} {
			t.Run(format+"/"+encoding, func(t *testing.T) {
				table := "bulk_raw_" + strings.ToLower(format) + "_" + encoding
				qualified := tableName(f.owner.Database, table)
				f.post(t, "CREATE TABLE "+qualified+" (n UInt64,amount Decimal(18,6),s Nullable(String)) ENGINE=Memory", nil)
				text := "comma,quote \" and β"
				var data []byte
				switch format {
				case "CSV":
					data = []byte("1,0.000001,\"comma,quote \"\" and β\"\n2,-0.000001,\\N\n3,0.000000,\"\"\n")
				case "JSONEachRow":
					data = []byte("{\"n\":1,\"amount\":\"0.000001\",\"s\":\"comma,quote \\\" and β\"}\n{\"n\":2,\"amount\":\"-0.000001\",\"s\":null}\n{\"n\":3,\"amount\":\"0.000000\",\"s\":\"\"}\n")
				case "RowBinary":
					data = interopBulkRowBinary()
					text = string([]byte{0xff, 0, 1})
				}
				artifact := data
				if encoding == "gzip" {
					artifact = interopBulkGzip(t, data)
				}
				out, err := f.driver.RawImport(context.Background(), f.config("http"), clickhouse.RawImportRequest{Database: f.owner.Database, Table: table, Columns: []string{"n", "amount", "s"}, Options: clickhouse.RawOptions{Format: format, InputEncoding: encoding, QueryID: "bulk-raw-import-" + table}}, io.NopCloser(bytes.NewReader(artifact)))
				if err != nil || out.Completion == "" || out.Bytes == nil || *out.Bytes != uint64(len(artifact)) {
					t.Fatalf("raw import %+v %v; artifact bytes=%d", out, err, len(artifact))
				}
				// Independent server values distinguish tiny decimals, NULL, empty,
				// Unicode/quoting and non-UTF8 bytes from a symmetric codec error.
				oracle := f.post(t, "SELECT n,toString(amount),isNull(s),hex(ifNull(s,'')) FROM "+qualified+" ORDER BY n FORMAT TabSeparated", nil)
				want := fmt.Sprintf("1\t0.000001\t0\t%X\n2\t-0.000001\t1\t\n3\t0\t0\t\n", []byte(text))
				if string(oracle) != want {
					t.Fatalf("independent raw values\ngot %q\nwant %q", oracle, want)
				}
				selectSQL := "SELECT n,amount,s FROM " + qualified + " ORDER BY n"
				settings := map[string]string{"output_format_json_quote_64bit_integers": "1", "output_format_json_quote_decimals": "1"}
				expected := f.post(t, selectSQL+" FORMAT "+format, nil, settings)
				var destination bytes.Buffer
				out, err = f.driver.RawExport(context.Background(), f.config("http"), clickhouse.RawExportRequest{Database: f.owner.Database, Statement: selectSQL, Options: clickhouse.RawOptions{Format: format, OutputEncoding: encoding, Settings: settings, QueryID: "bulk-raw-export-" + table}}, &destination)
				if err != nil || out.Completion == "" || out.Bytes == nil || *out.Bytes != uint64(destination.Len()) {
					t.Fatalf("raw export %+v %v; artifact bytes=%d", out, err, destination.Len())
				}
				actual := destination.Bytes()
				if encoding == "gzip" {
					r, err := gzip.NewReader(bytes.NewReader(actual))
					if err != nil {
						t.Fatal(err)
					}
					actual, err = io.ReadAll(r)
					closeErr := r.Close()
					if err != nil || closeErr != nil {
						t.Fatal(err, closeErr)
					}
				}
				if !bytes.Equal(actual, expected) {
					t.Fatalf("server FORMAT bytes changed: format=%s encoding=%s\ngot %x\nwant %x", format, encoding, actual, expected)
				}
				if format == "RowBinary" && !bytes.Equal(actual, data) {
					t.Fatalf("independently encoded RowBinary bytes changed\ngot %x\nwant %x", actual, data)
				}
			})
		}
	}
}

func TestClickHouseBulkRawLateError(t *testing.T) {
	f := newInterop(t)
	var destination bytes.Buffer
	// A nonconstant predicate beyond the HTTP buffer should emit earlier blocks.
	// No artifact may be reported complete after the actual server exception.
	out, err := f.driver.RawExport(context.Background(), f.config("http"), clickhouse.RawExportRequest{Database: f.owner.Database, Statement: "SELECT number,throwIf(number=1000000,'owned bulk late failure') FROM numbers(1001000)", Options: clickhouse.RawOptions{Format: "CSV", Settings: map[string]string{"max_block_size": "1000"}, QueryID: "bulk-raw-late-error"}}, &destination)
	if err == nil || out.Completion != "" {
		t.Fatalf("late exception reported success: %+v %v", out, err)
	}
	if !strings.Contains(err.Error(), "owned bulk late failure") {
		t.Fatalf("midstream failure did not prove intended server exception: %v", err)
	}
	if destination.Len() == 0 {
		t.Fatalf("late-error fixture emitted no prior FORMAT bytes; this did not exercise a midstream error: %v", err)
	}
	if bytes.Contains(destination.Bytes(), []byte("owned bulk late failure")) {
		t.Fatal("exception envelope leaked into FORMAT artifact")
	}
}
