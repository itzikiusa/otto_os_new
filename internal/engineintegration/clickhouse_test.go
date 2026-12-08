//go:build otto_clickhouse_interop

// This suite requires scripts/verify_clickhouse_interop.py's owned, isolated
// server. Missing prerequisites fail instead of skipping an integration gate.
package engineintegration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/exporter"
	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
)

type interopOwnership struct {
	Nonce      string `json:"nonce"`
	HTTPPort   int    `json:"http_port"`
	NativePort int    `json:"native_port"`
	Database   string `json:"database"`
	SQLWorker  string `json:"sql_worker"`
	ServerPID  int    `json:"server_pid"`
}
type interopFixture struct {
	owner    interopOwnership
	endpoint string
	client   *http.Client
	driver   *clickhouse.Driver
}

func required(t *testing.T, key string) string {
	t.Helper()
	value := os.Getenv(key)
	if value == "" {
		t.Fatalf("%s is required; run scripts/verify_clickhouse_interop.py", key)
	}
	return value
}
func newInterop(t *testing.T) *interopFixture {
	t.Helper()
	root := required(t, "OTTO_CH_INTEROP_ROOT")
	if !filepath.IsAbs(root) || !strings.HasPrefix(filepath.Base(root), "otto-clickhouse-interop-") {
		t.Fatal("invalid private fixture root")
	}
	raw, err := os.ReadFile(filepath.Join(root, "ownership.json"))
	if err != nil {
		t.Fatal(err)
	}
	var owner interopOwnership
	if err = json.Unmarshal(raw, &owner); err != nil {
		t.Fatal(err)
	}
	if owner.Nonce != required(t, "OTTO_CH_INTEROP_NONCE") || len(owner.Nonce) != 32 || owner.ServerPID <= 0 {
		t.Fatal("owned fixture identity does not match")
	}
	endpoint := required(t, "OTTO_CH_INTEROP_HTTP_URL")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Hostname() != "127.0.0.1" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		t.Fatal("fixture must be an explicit loopback HTTP endpoint")
	}
	if u.Port() != strconv.Itoa(owner.HTTPPort) || owner.HTTPPort < 1 || owner.NativePort < 1 || owner.NativePort > 65535 || owner.NativePort == owner.HTTPPort {
		t.Fatal("fixture ports do not match ownership")
	}
	if owner.Database != required(t, "OTTO_CH_INTEROP_DATABASE") || !strings.HasPrefix(owner.Database, "otto_interop_") {
		t.Fatal("private database identity mismatch")
	}
	for _, r := range owner.Database {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			t.Fatal("invalid private database identifier")
		}
	}
	binary := required(t, "OTTO_CH_INTEROP_SQL_WORKER")
	if binary != owner.SQLWorker || !filepath.IsAbs(binary) {
		t.Fatal("SQL worker ownership mismatch")
	}
	if info, e := os.Stat(binary); e != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		t.Fatalf("actual SQL worker is unavailable: %v", e)
	}
	parser, err := sqlast.NewClient(sqlast.ClientOptions{Executable: binary, RequestTimeout: 15 * time.Second, IdleTimeout: time.Second, QueueCapacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := parser.Close(); e != nil {
			t.Error(e)
		}
	})
	driver, err := clickhouse.New(parser)
	if err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("interop redirects are forbidden") }}
	f := &interopFixture{owner: owner, endpoint: endpoint, client: client, driver: driver}
	t.Cleanup(func() {
		client.CloseIdleConnections()
		for _, mode := range []string{"native", "http"} {
			driver.Close(context.Background(), f.config(mode).CacheKey())
		}
	})
	f.post(t, "CREATE DATABASE IF NOT EXISTS `"+owner.Database+"`", nil)
	return f
}
func (f *interopFixture) config(mode string) model.Config {
	port := f.owner.HTTPPort
	if mode == "native" {
		port = f.owner.NativePort
	}
	user, database := "default", f.owner.Database
	return model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Clickhouse, Host: "127.0.0.1", Port: uint16(port), User: &user, Database: &database, TLS: dbconfig.TLSConfig{Mode: dbconfig.Disabled, Verify: true}, Params: map[string]json.RawMessage{"transport": json.RawMessage(strconv.Quote(mode))}})
}
func (f *interopFixture) post(t *testing.T, sql string, data []byte, scoped ...map[string]string) []byte {
	t.Helper()
	u, _ := url.Parse(f.endpoint)
	q := u.Query()
	q.Set("database", "default")
	q.Set("query", sql)
	q.Set("output_format_json_quote_64bit_integers", "1")
	q.Set("output_format_json_quote_decimals", "1")
	q.Set("output_format_json_map_as_array_of_tuples", "1")
	q.Set("output_format_json_named_tuples_as_objects", "0")
	q.Set("input_format_csv_empty_as_default", "1")
	q.Set("flatten_nested", "0")
	for _, settings := range scoped {
		for key, value := range settings {
			q.Set(key, value)
		}
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, u.String(), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-ClickHouse-User", "default")
	response, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8*1024*1024+1))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 8*1024*1024 {
		t.Fatal("synthetic fixture unexpectedly exceeded 8MiB diagnostic bound")
	}
	if response.StatusCode != 200 {
		t.Fatalf("actual private ClickHouse rejected fixture SQL: status=%d body=%s sql=%s", response.StatusCode, raw, sql)
	}
	return raw
}
func (f *interopFixture) run(t *testing.T, mode, sql string) model.QueryResult {
	t.Helper()
	maximum := uint64(100)
	timeout := uint64(15000)
	result, err := f.driver.Run(context.Background(), f.config(mode), model.QueryRequest{Statement: sql, MaxRows: &maximum, TimeoutMS: &timeout})
	if err != nil {
		t.Fatalf("%s actual driver: %v; sql=%s", mode, err, sql)
	}
	if result.Errored || result.Truncated || result.CellsTruncated || len(result.MoreResults) != 0 {
		t.Fatalf("fixture was not fully decoded: %+v", result)
	}
	return result
}

type oracleReply struct {
	Meta []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"meta"`
	Data [][]any `json:"data"`
}

func (f *interopFixture) oracle(t *testing.T, sql string) oracleReply {
	t.Helper()
	raw := f.post(t, sql+" FORMAT JSONCompact", nil)
	var oracle oracleReply
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&oracle); err != nil {
		t.Fatal(err)
	}
	if oracle.Meta == nil || oracle.Data == nil {
		t.Fatalf("incomplete actual server oracle: %s", raw)
	}
	return oracle
}
func tableName(database, name string) string { return "`" + database + "`.`" + name + "`" }
func decimalText(precision, scale int, which string) string {
	zero := "0"
	unit := "1"
	maximum := strings.Repeat("9", precision)
	if scale > 0 {
		zero += "." + strings.Repeat("0", scale)
		unit = "0." + strings.Repeat("0", scale-1) + "1"
		maximum = strings.Repeat("9", precision-scale) + "." + strings.Repeat("9", scale)
	}
	switch which {
	case "zero":
		return zero
	case "unit":
		return unit
	case "negative_unit":
		return "-" + unit
	case "maximum":
		return maximum
	case "negative_maximum":
		return "-" + maximum
	}
	panic("unknown fixture decimal")
}

// The first real-engine run (reports/local/clickhouse-interop-20261023T172401-6bc89a58)
// proved ClickHouse JSON/toString trims fractional zeros. Native grid decimals
// intentionally retain declared scale under the approved decoder correction.
// Keep two independent exact-string goldens; never coerce either through floats.
func serverDecimalValue(value any) any {
	switch v := value.(type) {
	case string:
		if strings.Contains(v, ".") {
			v = strings.TrimRight(strings.TrimRight(v, "0"), ".")
		}
		if v == "-0" {
			return "0"
		}
		return v
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = serverDecimalValue(x)
		}
		return out
	default:
		return value
	}
}
func decimalCoefficient(t *testing.T, value string, scale int) string {
	t.Helper()
	negative := strings.HasPrefix(value, "-")
	value = strings.TrimPrefix(value, "-")
	whole, fraction, hasFraction := strings.Cut(value, ".")
	if !hasFraction {
		fraction = ""
	}
	if len(fraction) > scale {
		t.Fatalf("decimal %q exceeds declaredscale%d", value, scale)
	}
	digits := whole + fraction + strings.Repeat("0", scale-len(fraction))
	for _, r := range digits {
		if r < '0' || r > '9' {
			t.Fatalf("nondecimal fixture text %q", value)
		}
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return "0"
	}
	if negative {
		return "-" + digits
	}
	return digits
}
func assertRows(t *testing.T, got [][]any, want [][]any) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("rows=%d want=%d data=%#v", len(got), len(want), got)
	}
	for i := range want {
		if len(got[i]) != len(want[i]) {
			t.Fatalf("row%d columns=%d want=%d", i, len(got[i]), len(want[i]))
		}
		for j := range want[i] {
			if j == 0 {
				if fmt.Sprint(got[i][j]) != fmt.Sprint(want[i][j]) {
					t.Fatalf("row%d id=%v want=%v", i, got[i][j], want[i][j])
				}
				continue
			}
			if !reflect.DeepEqual(got[i][j], want[i][j]) {
				t.Fatalf("row%d column%d got=%#v (%T) want=%#v (%T)", i, j, got[i][j], got[i][j], want[i][j], want[i][j])
			}
		}
	}
}
func TestClickHouseDecimalInterop(t *testing.T) {
	f := newInterop(t)
	for _, spec := range []struct{ precision, scale int }{{9, 0}, {9, 2}, {18, 0}, {18, 6}, {38, 0}, {38, 18}, {76, 0}, {76, 38}} {
		t.Run(fmt.Sprintf("Decimal%d_scale%d", spec.precision, spec.scale), func(t *testing.T) {
			ty := fmt.Sprintf("Decimal(%d,%d)", spec.precision, spec.scale)
			name := fmt.Sprintf("decimal_%d_%d", spec.precision, spec.scale)
			table := tableName(f.owner.Database, name)
			ddl := "(case_id UInt32, value " + ty + ", nullable_value Nullable(" + ty + "), array_value Array(" + ty + "), map_value Map(String," + ty + "), tuple_value Tuple(" + ty + ",Nullable(" + ty + "))) ENGINE=Memory"
			f.post(t, "CREATE TABLE "+table+" "+ddl, nil)
			want := [][]any{}
			serverWant := [][]any{}
			unit := decimalText(spec.precision, spec.scale, "negative_unit")
			zero := decimalText(spec.precision, spec.scale, "zero")
			cast := func(value string) string { return "CAST('" + value + "' AS " + ty + ")" }
			values := []string{}
			for _, which := range []string{"zero", "unit", "negative_unit", "maximum", "negative_maximum"} {
				values = append(values, decimalText(spec.precision, spec.scale, which))
			}
			if spec.precision == 18 && spec.scale == 6 {
				values = append(values, "1.230000")
			}
			for i, value := range values {
				nullableSQL := cast(value)
				var nullable any = value
				if i == 0 {
					nullableSQL = "NULL"
					nullable = nil
				}
				sql := fmt.Sprintf("INSERT INTO %s VALUES (%d,%s,%s,[%s,%s,%s],map('duplicate',%s,'duplicate',%s),tuple(%s,NULL))", table, i+1, cast(value), nullableSQL, cast(value), cast(unit), cast(zero), cast(value), cast(unit), cast(value))
				f.post(t, sql, nil)
				nativeRow := []any{i + 1, value, nullable, []any{value, unit, zero}, []any{[]any{"duplicate", value}, []any{"duplicate", unit}}, []any{value, nil}, serverDecimalValue(value)}
				want = append(want, nativeRow)
				serverWant = append(serverWant, serverDecimalValue(nativeRow).([]any))
			}
			selectSQL := "SELECT case_id,value,nullable_value,array_value,map_value,tuple_value,toString(value) AS server_text FROM " + table + " ORDER BY case_id"
			oracle := f.oracle(t, selectSQL)
			assertRows(t, oracle.Data, serverWant)
			serverType := f.oracle(t, "SELECT toTypeName(value) AS type FROM "+table+" LIMIT 1").Data[0][0].(string)
			for _, mode := range []string{"http", "native"} {
				t.Run(mode, func(t *testing.T) {
					result := f.run(t, mode, selectSQL)
					expected := want
					if mode == "http" {
						expected = serverWant
					}
					assertRows(t, result.Rows, expected)
					for i, row := range result.Rows {
						value, ok := row[1].(string)
						if !ok {
							t.Fatalf("decimal must stay losslessstring, got %T", row[1])
						}
						if decimalCoefficient(t, value, spec.scale) != decimalCoefficient(t, want[i][1].(string), spec.scale) {
							t.Fatalf("stored decimal coefficient mismatch row%d", i)
						}
					}
					if len(result.Columns) != len(oracle.Meta) {
						t.Fatal("metadata count", result.Columns, oracle.Meta)
					}
					for i, column := range result.Columns {
						if column.TypeHint == nil || column.Name != oracle.Meta[i].Name || *column.TypeHint != oracle.Meta[i].Type {
							t.Fatalf("metadata%d got=%#v oracle=%#v", i, column, oracle.Meta[i])
						}
					}
					if *result.Columns[1].TypeHint != serverType {
						t.Fatalf("decimal physical metadata differs from server toTypeName: %s != %s", *result.Columns[1].TypeHint, serverType)
					}
					for _, format := range []model.ExportFormat{model.CSVWithNames, model.NDJSON} {
						t.Run(string(format), func(t *testing.T) {
							var output bytes.Buffer
							exportSQL := "SELECT case_id,value,nullable_value FROM " + table + " ORDER BY case_id"
							counts, err := f.driver.ExportToWriter(context.Background(), f.config(mode), exportSQL, nil, format, nil, exporter.NewDirectWriter(&output))
							if err != nil {
								t.Fatal(err)
							}
							if output.Len() == 0 || counts.Bytes != uint64(output.Len()) {
								t.Fatalf("export output/count mismatch: %+v bytes%d", counts, output.Len())
							}
							inputFormat := "CSVWithNames"
							if format == model.NDJSON {
								inputFormat = "JSONEachRow"
							}
							copyTable := tableName(f.owner.Database, name+"_"+mode+"_"+string(format))
							f.post(t, "CREATE TABLE "+copyTable+" (case_id UInt32,value "+ty+",nullable_value Nullable("+ty+")) ENGINE=Memory", nil)
							f.post(t, "INSERT INTO "+copyTable+" FORMAT "+inputFormat, output.Bytes())
							roundtrip := f.oracle(t, "SELECT case_id,value,nullable_value FROM "+copyTable+" ORDER BY case_id")
							scalarWant := [][]any{}
							for _, row := range serverWant {
								scalarWant = append(scalarWant, append([]any{}, row[:3]...))
							}
							assertRows(t, roundtrip.Data, scalarWant)
						})
					}
				})
			}
		})
	}
}

func TestClickHouseWrapperInterop(t *testing.T) {
	f := newInterop(t)
	// These are deliberately separate from the mandatory decimal matrix. A
	// server/driver rejection is an explicit failed discovery, never a skip.
	cases := []struct {
		name, ty, input string
		want            any
	}{
		{"simple_aggregate_decimal", "SimpleAggregateFunction(min,Decimal(18,6))", "toDecimal64('0.000001',6)", "0.000001"},
		{"simple_aggregate_datetime", "SimpleAggregateFunction(max,DateTime64(6,'UTC'))", "toDateTime64('2024-01-02 03:04:05.000001',6,'UTC')", "2024-01-02 03:04:05.000001"},
		// Real26.7 rejects sum/Decimal18 because its aggregate result is
		// Decimal38; retain legal min/max18 and separate sum38 in both signs.
		{"simple_aggregate_sum_decimal", "SimpleAggregateFunction(sum,Decimal(38,6))", "toDecimal128('0.000001',6)", "0.000001"},
		{"simple_aggregate_sum_negative_decimal", "SimpleAggregateFunction(sum,Decimal(38,6))", "toDecimal128('-0.000001',6)", "-0.000001"},
		{"variant_decimal", "Variant(Decimal(18,6),String)", "toDecimal64('0.000001',6)", "0.000001"},
		{"time", "Time", "CAST('01:01:01' AS Time)", "01:01:01"},
		{"nested_wide", "Nested(i Int64)", "[tuple(toInt64('9007199254740993'))]", []any{[]any{"9007199254740993"}}},
		{"dynamic_decimal", "Dynamic", "toDecimal64('0.000001',6)", "0.000001"},
		{"simple_aggregate_negative_decimal", "SimpleAggregateFunction(max,Decimal(18,6))", "toDecimal64('-0.000001',6)", "-0.000001"},
		{"dynamic_wide", "Dynamic", "toInt64('9007199254740993')", "9007199254740993"},
		{"dynamic_map_duplicates", "Dynamic", "map('k',toInt64(1),'k',toInt64(2))", []any{[]any{"k", "1"}, []any{"k", "2"}}},
		{"datetime64_2299_p0", "DateTime64(0,'UTC')", "toDateTime64('2299-12-31 23:59:59',0,'UTC')", "2299-12-31 23:59:59"},
		{"datetime64_2299_p3", "DateTime64(3,'UTC')", "toDateTime64('2299-12-31 23:59:59.999',3,'UTC')", "2299-12-31 23:59:59.999"},
		{"datetime64_2299_p6", "DateTime64(6,'UTC')", "toDateTime64('2299-12-31 23:59:59.999999',6,'UTC')", "2299-12-31 23:59:59.999999"},
		{"datetime64_1900_p6", "DateTime64(6,'UTC')", "toDateTime64('1900-01-01 00:00:00.000001',6,'UTC')", "1900-01-01 00:00:00.000001"},
		{"datetime64_2262_p9", "DateTime64(9,'UTC')", "toDateTime64('2262-04-11 23:47:16.854775807',9,'UTC')", "2262-04-11 23:47:16.854775807"},
		{"json_typed_wide", "JSON(a Int64)", "CAST('{\"a\":9007199254740993}' AS JSON(a Int64))", map[string]any{"a": "9007199254740993"}},
		{"json_typed_datetime_p0", "JSON(a DateTime64(0,'UTC'))", "CAST('{\"a\":\"2299-12-31 23:59:59\"}' AS JSON(a DateTime64(0,'UTC')))", map[string]any{"a": "2299-12-31 23:59:59"}},
		{"json_typed_datetime_p3", "JSON(a DateTime64(3,'UTC'))", "CAST('{\"a\":\"2299-12-31 23:59:59.999\"}' AS JSON(a DateTime64(3,'UTC')))", map[string]any{"a": "2299-12-31 23:59:59.999"}},
		{"json_typed_datetime_p6", "JSON(a DateTime64(6,'UTC'))", "CAST('{\"a\":\"2299-12-31 23:59:59.999999\"}' AS JSON(a DateTime64(6,'UTC')))", map[string]any{"a": "2299-12-31 23:59:59.999999"}},
		{"json_typed_map_duplicates", "JSON(a Map(String,Int64))", "CAST('{\"a\":{\"k\":1,\"k\":2}}' AS JSON(a Map(String,Int64)))", map[string]any{"a": []any{[]any{"k", "1"}, []any{"k", "2"}}}},
		{"json_typed_map_wide", "JSON(a Map(String,Int64))", "CAST('{\"a\":{\"k\":-9007199254740993}}' AS JSON(a Map(String,Int64)))", map[string]any{"a": []any{[]any{"k", "-9007199254740993"}}}},
		// Textual JSON conversion loses intrinsic DateTime64/Map types (and
		// rejects duplicate object keys). Insert these exact values as Native
		// JSON object-v3 data, then verify actual server Dynamic child types.
		{"json_dynamic_datetime_p0", "JSON", "", map[string]any{"a": "2299-12-31 23:59:59"}},
		{"json_dynamic_datetime_p3", "JSON", "", map[string]any{"a": "2299-12-31 23:59:59.999"}},
		{"json_dynamic_datetime_p6", "JSON", "", map[string]any{"a": "2299-12-31 23:59:59.999999"}},
		{"json_dynamic_map_duplicates", "JSON", "", map[string]any{"a": []any{[]any{"k", "1"}, []any{"k", "2"}}}},
		{"json_dynamic_map_wide", "JSON", "", map[string]any{"a": []any{[]any{"k", "-9007199254740993"}}}},
		{"json_quoted_space", "JSON(`my field` Int64)", "CAST('{\"my field\":9007199254740993}' AS JSON(`my field` Int64))", map[string]any{"my field": "9007199254740993"}},
		{"json_quoted_comma", "JSON(`my,field` Int64)", "CAST('{\"my,field\":9007199254740993}' AS JSON(`my,field` Int64))", map[string]any{"my,field": "9007199254740993"}},
		{"json_context", "JSON", "CAST('{\"amount\":1,\"nested\":{\"x\":\"y\"}}' AS JSON)", map[string]any{"amount": "1", "nested": map[string]any{"x": "y"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			table := tableName(f.owner.Database, "wrapper_"+c.name)
			f.post(t, "CREATE TABLE "+table+" (value "+c.ty+") ENGINE=Memory", nil)
			if strings.HasPrefix(c.name, "json_dynamic_") {
				f.insertDynamicJSON(t, table, c.name)
			} else {
				f.post(t, "INSERT INTO "+table+" SELECT "+c.input, nil)
			}
			oracle := f.oracle(t, "SELECT value,toTypeName(value) AS server_type,toString(value) AS server_text FROM "+table)
			if len(oracle.Data) != 1 || len(oracle.Meta) != 3 {
				t.Fatalf("wrapper oracle incomplete: %#v", oracle)
			}
			t.Logf("discovery %s server_type=%v server_text=%v", c.name, oracle.Data[0][1], oracle.Data[0][2])
			if strings.HasPrefix(c.name, "json_dynamic_") {
				subtype := f.oracle(t, "SELECT dynamicType(value.a) AS subtype FROM "+table)
				if len(subtype.Data) != 1 || len(subtype.Data[0]) != 1 {
					t.Fatal("dynamic subtype oracle missing", subtype)
				}
				actual, ok := subtype.Data[0][0].(string)
				if !ok {
					t.Fatal("dynamic subtype must be string", subtype)
				}
				expected := "Map(String,Int64)"
				if strings.Contains(c.name, "datetime") {
					precision := strings.TrimPrefix(c.name, "json_dynamic_datetime_p")
					expected = "DateTime64(" + precision + ",'UTC')"
				}
				if strings.ReplaceAll(actual, " ", "") != expected {
					t.Fatalf("fixture did not preserve intended Dynamic childtype: got%s want%s; no decoder coverage claimed", actual, expected)
				}
				t.Logf("discovery %s actual Dynamic childtype=%s", c.name, actual)
			}
			for _, mode := range []string{"http", "native"} {
				t.Run(mode, func(t *testing.T) {
					result := f.run(t, mode, "SELECT value FROM "+table)
					if len(result.Rows) != 1 || len(result.Rows[0]) != 1 {
						t.Fatal(result.Rows)
					}
					if len(result.Columns) != 1 || result.Columns[0].TypeHint == nil || *result.Columns[0].TypeHint != oracle.Meta[0].Type {
						t.Fatalf("wrapper metadata mismatch: %#v oracle=%#v", result.Columns, oracle.Meta[0])
					}
					got := result.Rows[0][0]
					// JSON numbers are compared as exact JSON documents; no float64
					// conversion or loss of a Decimal's trailing zeros is permitted.
					if strings.HasPrefix(c.name, "json_") {
						a, _ := json.Marshal(got)
						b, _ := json.Marshal(c.want)
						if !bytes.Equal(a, b) {
							t.Fatalf("JSON wrapper got=%s want=%s", a, b)
						}
					} else if !reflect.DeepEqual(got, c.want) {
						t.Fatalf("wrapper got=%#v (%T) want=%#v", got, got, c.want)
					}
				})
			}
		})
	}
}

// interopJSONInput implements only a one-row JSON object-v3 producer. State and
// data are deliberately separate, as required by Native column serialization.
// This test fixture does not call the driver decoder or upstream scalar Row/
// DateTime64 encoders to derive bytes, keeping its value oracle independent.
type interopJSONInput struct{ state, data []byte }

func (c interopJSONInput) Type() proto.ColumnType       { return "JSON" }
func (c interopJSONInput) Rows() int                    { return 1 }
func (c interopJSONInput) EncodeState(b *proto.Buffer)  { b.PutRaw(c.state) }
func (c interopJSONInput) EncodeColumn(b *proto.Buffer) { b.PutRaw(c.data) }
func (c interopJSONInput) WriteColumn(w *proto.Writer)  { w.ChainBuffer(c.EncodeColumn) }

func dynamicJSONInput(t *testing.T, name string) interopJSONInput {
	t.Helper()
	var payload proto.Buffer
	child := "Map(String, Int64)"
	if strings.HasPrefix(name, "json_dynamic_datetime_p") {
		precision, err := strconv.Atoi(strings.TrimPrefix(name, "json_dynamic_datetime_p"))
		if err != nil || (precision != 0 && precision != 3 && precision != 6) {
			t.Fatalf("unknown datetime fixture %q", name)
		}
		scale := int64(1)
		for i := 0; i < precision; i++ {
			scale *= 10
		}
		// Unix seconds stay in range for year2299; UnixNano would overflow.
		seconds := time.Date(2299, 12, 31, 23, 59, 59, 0, time.UTC).Unix()
		payload.PutInt64(seconds*scale + scale - 1)
		child = fmt.Sprintf("DateTime64(%d, 'UTC')", precision)
	} else {
		switch name {
		case "json_dynamic_map_duplicates":
			payload.PutUInt64(2) // cumulative Map array offset for this row
			payload.PutString("k")
			payload.PutString("k")
			payload.PutInt64(1)
			payload.PutInt64(2)
		case "json_dynamic_map_wide":
			payload.PutUInt64(1)
			payload.PutString("k")
			payload.PutInt64(-9007199254740993)
		default:
			t.Fatalf("unknown Dynamic JSON fixture %q", name)
		}
	}
	var state, data proto.Buffer
	// Exact modern JSON object/Dynamic serialization used by the pinned
	// official codec: one announced dynamic path, one intrinsic child type.
	state.PutUInt64(3)
	state.PutUVarInt(1)
	state.PutString("a")
	state.PutUInt64(3)
	state.PutUVarInt(1)
	state.PutString(child)
	data.PutUInt8(0) // the row chooses intrinsic child type index0
	data.PutRaw(payload.Buf)
	return interopJSONInput{state: state.Buf, data: data.Buf}
}
func (f *interopFixture) insertDynamicJSON(t *testing.T, table, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := ch.Dial(ctx, ch.Options{
		Address:  fmt.Sprintf("127.0.0.1:%d", f.owner.NativePort),
		Database: f.owner.Database, User: "default", Compression: ch.CompressionLZ4,
		DialTimeout: 5 * time.Second, HandshakeTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("Native JSON fixture connect: %v", err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := conn.Do(ctx, ch.Query{Body: "INSERT INTO " + table + " (value) VALUES", Input: proto.Input{{Name: "value", Data: dynamicJSONInput(t, name)}}}); err != nil {
		t.Fatalf("Native JSON fixture INSERT %s: %v", name, err)
	}
}
