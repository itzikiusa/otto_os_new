package clickhouse

import (
	"bytes"
	"context"
	"fmt"
	"github.com/ClickHouse/ch-go/proto"
	"io"
	"net/http"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strings"
	"testing"
	"time"
)

// No real network: fixed encoded native blocks and a private HTTP RoundTripper.
func TestSourceRegressionNativeStringUsesRustLossySequences(t *testing.T) {
	col := new(proto.ColStr)
	col.Append(string([]byte{0xf0, 0x9f}))
	var block proto.Block
	r := newNativeResult(time.UTC)
	if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, col))), proto.Version, r); e != nil {
		t.Fatal(e)
	}
	if got := r.Row(0)[0]; got != "\ufffd" {
		t.Fatalf("source String::from_utf8_lossy incomplete4byte sequence emits one replacement; got %q", got)
	}
}
func TestSourceRegressionNativeUnknownEnumKeepsNumericBacking(t *testing.T) {
	for _, tc := range []struct {
		ty   string
		data []byte
		want int64
	}{{"Enum8('one'=1)", []byte{2}, 2}, {"Enum16('one'=1)", []byte{2, 0}, 2}} {
		t.Run(tc.ty, func(t *testing.T) {
			in := rawNativeInput{ty: proto.ColumnType(tc.ty), rows: 1, data: tc.data}
			var block proto.Block
			r := newNativeResult(time.UTC)
			if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, in))), proto.Version, r); e != nil {
				t.Fatal(e)
			}
			if got := r.Row(0)[0]; got != tc.want {
				t.Fatalf("source Enum fallback retains integer %d; got %#v", tc.want, got)
			}
		})
	}
}
func TestSourceRegressionHTTPTextUsesRustLossySequences(t *testing.T) {
	conn := &httpConnection{}
	response := &http.Response{Body: io.NopCloser(bytes.NewReader([]byte{0xf0, 0x9f})), Header: http.Header{}}
	got, e := conn.readCapped(context.Background(), response)
	if e != nil || got != "\ufffd" {
		t.Fatalf("source String::from_utf8_lossy gives one replacement; got %q err %v", got, e)
	}
}

type sourceRegressionTransport func(*http.Request) (*http.Response, error)

func (f sourceRegressionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type sourceRegressionParser struct{}

func (sourceRegressionParser) Parse(context.Context, sqlast.Dialect, string) (*sqlast.Document, error) {
	return nil, fmt.Errorf("unused")
}
func (sourceRegressionParser) Format(context.Context, sqlast.FormatRequest) (string, error) {
	return "", fmt.Errorf("unused")
}
func (sourceRegressionParser) Tokenize(context.Context, sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	return &sqlast.Tokens{ParserVersion: sqlast.ParserVersion, Tokens: []sqlast.TokenWithSpan{}}, nil
}
func TestSourceRegressionDriverTestPreservesSourceErrorPrefix(t *testing.T) {
	cfg := fixtureConfig(8123)
	conns := newConnections(sourceRegressionParser{})
	conns.http.InsertReady(cfg.CacheKey(), &http.Client{Transport: sourceRegressionTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 500, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("fixture server rejected query"))}, nil
	})})
	driver, e := driverWithConnections(conns)
	if e != nil {
		t.Fatal(e)
	}
	got, e := driver.Test(context.Background(), cfg)
	if e != nil || got.OK || got.Message != "upstream: fixture server rejected query" {
		t.Fatalf("source query_rows returns Error::Upstream before TestResult.message: %#v err %v", got, e)
	}
}
func TestSourceRegressionPlanMalformedSerdeJSONFallsBackToText(t *testing.T) {
	for _, bad := range []string{`{"Plan":"\ud800"}`, `{"Plan":1e999}`} {
		t.Run(bad, func(t *testing.T) {
			f := &catalogFixture{reply: func(sql string) (rawRows, error) {
				if strings.HasPrefix(sql, "EXPLAIN json = 1 ") {
					return rawRows{Data: [][]any{{bad}}}, nil
				}
				return rawRows{Data: [][]any{{"source fallback"}}}, nil
			}}
			got, e := (intelligence{queries: f}).QueryPlan(context.Background(), fixtureConfig(8123), "SELECT 1", nil)
			if e != nil || len(f.queries) != 2 {
				t.Fatalf("source serde_json::from_str rejects malformed JSON and issues plain EXPLAIN; got queries=%v raw=%#v err=%v", f.queries, got.Raw, e)
			}
		})
	}
}
func TestSourceRegressionNativeTimeoutIncludesSetup(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET ") {
			time.Sleep(1100 * time.Millisecond)
		}
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = []byte(`"native"`)
	seconds := uint64(1)
	conns := newConnections(sourceRegressionParser{})
	_, e := conns.nativeRows(context.Background(), cfg, "SELECT 1", queryOptions{TimeoutSecs: &seconds})
	if e == nil || e.Error() != "clickhouse: native query timed out after 1s" {
		t.Fatalf("source outer timeout covers native_connect/configure_native too; got %v", e)
	}
}
func TestSourceRegressionNativeTotalsAreNotAppendedAsDataRows(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET ") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		main := new(proto.ColUInt64)
		main.Append(1)
		fixtureNativeRows(b, []proto.InputColumn{{Name: "n", Data: main}}, 1)
		total := new(proto.ColUInt64)
		total.Append(999)
		proto.ServerCodeTotals.Encode(b)
		b.PutString("")
		if e := (&proto.Block{Rows: 1, Columns: 1}).EncodeBlock(b, 54453, []proto.InputColumn{{Name: "n", Data: total}}); e != nil {
			panic(e)
		}
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = []byte(`"native"`)
	client, e := nativeConnect(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	rows, e := nativeQuery(context.Background(), client, "SELECT fixture GROUP BY fixture WITH TOTALS", nil)
	if e != nil || len(rows.Data) != 1 {
		t.Fatalf("source klickhouse client discards ServerPacket::Totals; got rows=%#v err=%v", rows.Data, e)
	}
}
func TestSourceRegressionNativeExtremesAreDiscarded(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET ") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		main := new(proto.ColUInt64)
		main.Append(1)
		fixtureNativeRows(b, []proto.InputColumn{{Name: "n", Data: main}}, 1)
		total := new(proto.ColUInt64)
		total.Append(999)
		proto.ServerCodeExtremes.Encode(b)
		b.PutString("")
		if e := (&proto.Block{Rows: 1, Columns: 1}).EncodeBlock(b, 54453, []proto.InputColumn{{Name: "n", Data: total}}); e != nil {
			panic(e)
		}
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = []byte(`"native"`)
	client, e := nativeConnect(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	rows, e := nativeQuery(context.Background(), client, "SELECT fixture GROUP BY fixture WITH TOTALS", nil)
	if e != nil || len(rows.Data) != 1 {
		t.Fatalf("source klickhouse client discards ServerPacket::Extremes; got rows=%#v err=%v", rows.Data, e)
	}
}
func TestSourceRegressionNativeGlobalLowCardinalityDictionary(t *testing.T) {
	var payload proto.Buffer
	payload.PutUInt64(0x500)
	payload.PutUInt64(1)
	payload.PutString("kept")
	payload.PutUInt64(1)
	payload.PutUInt8(0)
	input := rawNativeInput{ty: "LowCardinality(String)", rows: 1, state: func(b *proto.Buffer) { b.PutUInt64(1) }, data: payload.Buf}
	r := newNativeResult(time.UTC)
	var block proto.Block
	if e := block.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, input))), proto.Version, r); e != nil {
		t.Fatalf("source low_cardinality deserializer accepts global dictionary flags0x500 with uint8indices: %v", e)
	}
	if got := r.Row(0)[0]; got != "kept" {
		t.Fatal(got)
	}
}
func TestSourceRegressionNativeRawNullCellIsEmptyText(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if !strings.HasPrefix(q.Body, "SET ") {
			v := proto.NewColNullable[string](new(proto.ColStr))
			v.Append(proto.Null[string]())
			fixtureNativeRows(b, []proto.InputColumn{{Name: "v", Data: v}}, 1)
		}
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = []byte(`"native"`)
	got, e := newConnections(sourceRegressionParser{}).text(context.Background(), cfg, "SHOW CREATE fixture", queryOptions{})
	if e != nil || got != "" {
		t.Fatalf("source json_cell_to_text(Value::Null) must return empty text; got %q err %v", got, e)
	}
}
