package clickhouse

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2/lib/chcol"
	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/shopspring/decimal"
	"strings"
	"testing"
	"time"
)

func approvedTypeDecode(t *testing.T, ty string, payload []byte) any {
	t.Helper()
	r := newNativeResult(time.UTC)
	var b proto.Block
	if e := b.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, rawNativeInput{ty: proto.ColumnType(ty), rows: 1, data: payload}))), proto.Version, r); e != nil {
		t.Fatal(e)
	}
	return r.Row(0)[0]
}
func TestApprovedTypeRegressionSimpleAggregateDecimalScale(t *testing.T) {
	var p proto.Buffer
	p.PutInt64(1)
	got := approvedTypeDecode(t, "SimpleAggregateFunction(sum, Decimal(18,6))", p.Buf)
	if got != "0.000001" {
		t.Fatalf("fixedpoint loss: got %#v, want 0.000001", got)
	}
}
func TestApprovedTypeRegressionSimpleAggregateDateTime64(t *testing.T) {
	var p proto.Buffer
	p.PutInt64(1700000000123456)
	got := approvedTypeDecode(t, "SimpleAggregateFunction(max, DateTime64(6, 'UTC'))", p.Buf)
	if got != "2023-11-14 22:13:20.123456" {
		t.Fatalf("outer wrapper bypasses date display: %T %#v", got, got)
	}
}
func TestApprovedTypeRegressionVariantUsesDeclaredDecimalScale(t *testing.T) {
	sc := &column.ServerContext{Revision: proto.Version, Timezone: time.UTC, VersionMajor: 26, VersionMinor: 10}
	c, e := column.Type("Variant(Decimal(18,6), String)").Column("value", sc)
	if e != nil {
		t.Fatal(e)
	}
	if e = c.AppendRow(chcol.NewVariantWithType(decimal.RequireFromString("0.010000"), "Decimal(18,6)")); e != nil {
		t.Fatal(e)
	}
	r := newNativeResult(time.UTC)
	var b proto.Block
	if e = b.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, scalarNativeInput{c}))), proto.Version, r); e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(r.Row(0)[0])
	if e != nil {
		t.Fatal(e)
	}
	if string(raw) != `"0.010000"` {
		t.Fatalf("declared scale lost through Variant: %s", raw)
	}
}
func TestApprovedTypeRegressionFactoryCoverage(t *testing.T) {
	for _, ty := range []string{"Decimal32(6)", "Decimal64(6)", "Decimal128(6)", "Decimal256(6)", "BFloat16", "Time", "Time64(6)", "Variant(Int64, String)", "Dynamic", "JSON", "Nested(a Int64, b Decimal(18,6))", "SimpleAggregateFunction(sum, Decimal(18,6))", "AggregateFunction(sum, Decimal(18,6))", "QBit(Float32, 16)"} {
		_, e := newNativeColumn("v", ty, &column.ServerContext{Revision: proto.Version, Timezone: time.UTC}, 0)
		a := new(proto.ColAuto)
		ae := a.Infer(proto.ColumnType(ty))
		t.Logf("%s dynamic=%v auto=%v", ty, e, ae)
	}
}
func TestApprovedTypeRegressionTimeDisplay(t *testing.T) {
	var p proto.Buffer
	p.PutInt32(3661)
	got := approvedTypeDecode(t, "Time", p.Buf)
	raw, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	if string(raw) != `"01:01:01"` {
		t.Fatalf("Time rendered Go duration nanoseconds rather than time text: %s (%T)", raw, got)
	}
}
func TestApprovedTypeRegressionNestedWideIntSafety(t *testing.T) {
	var p proto.Buffer
	p.PutUInt64(1)
	p.PutInt64(9007199254740993)
	got := approvedTypeDecode(t, "Nested(a Int64)", p.Buf)
	raw, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	if string(raw) != `[["9007199254740993"]]` {
		t.Fatalf("Nested bypasses numeric normalization: %s (%T)", raw, got)
	}
}

func TestApprovedTypeRegressionDateTime64FullServerRange(t *testing.T) {
	var p proto.Buffer
	sec := time.Date(2299, 12, 31, 23, 59, 59, 0, time.UTC).Unix()
	p.PutInt64(sec)
	got := approvedTypeDecode(t, "DateTime64(0, 'UTC')", p.Buf)
	if got != "2299-12-31 23:59:59" {
		t.Fatalf("valid date wrapped: %#v", got)
	}
}
func TestApprovedTypeRegressionModernDynamicPreservesIntegerSafety(t *testing.T) {
	sc := &column.ServerContext{Revision: proto.Version, Timezone: time.UTC, VersionMajor: 26, VersionMinor: 10}
	c, e := column.Type("Dynamic").Column("value", sc)
	if e != nil {
		t.Fatal(e)
	}
	if e = c.AppendRow(chcol.NewDynamicWithType(int64(9007199254740993), "Int64")); e != nil {
		t.Fatal(e)
	}
	r := newNativeResult(time.UTC)
	var b proto.Block
	if e = b.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, scalarNativeInput{c}))), proto.Version, r); e != nil {
		t.Fatal("modern Dynamic wire failed", e)
	}
	raw, e := json.Marshal(r.Row(0)[0])
	if e != nil {
		t.Fatal(e)
	}
	if string(raw) != `"9007199254740993"` {
		t.Fatalf("modern Dynamic decoded but bypassed safe Int64 formatting: %s", raw)
	}
}

func TestApprovedTypeRegressionDynamicDuplicateMap(t *testing.T) {
	var p proto.Buffer
	p.PutUInt64(3)
	p.PutUVarInt(1)
	p.PutString("Map(String, Int64)")
	p.PutUInt8(0)
	p.PutUInt64(2)
	p.PutString("k")
	p.PutString("k")
	p.PutInt64(1)
	p.PutInt64(2)
	got := approvedTypeDecode(t, "Dynamic", p.Buf)
	raw, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	if string(raw) != `[["k","1"],["k","2"]]` {
		t.Fatalf("Dynamic Map duplicate keys lost: %s", raw)
	}
}
func TestApprovedTypeRegressionModernJSONObjectRetainsFields(t *testing.T) {
	sc := &column.ServerContext{Revision: proto.Version, Timezone: time.UTC, VersionMajor: 26, VersionMinor: 10}
	c, e := column.Type("JSON(a Int64)").Column("value", sc)
	if e != nil {
		t.Fatal(e)
	}
	obj := chcol.NewJSON()
	obj.SetValueAtPath("a", int64(9007199254740993))
	if e = c.AppendRow(obj); e != nil {
		t.Fatal(e)
	}
	r := newNativeResult(time.UTC)
	var b proto.Block
	if e = b.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, scalarNativeInput{c}))), proto.Version, r); e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(r.Row(0)[0])
	if e != nil {
		t.Fatal(e)
	}
	if string(raw) != `{"a":"9007199254740993"}` {
		t.Fatalf("JSON object field or integer safety lost: %s", raw)
	}
}

// approvedWrapAuditValue builds native wire bytes without invoking a scalar Row or
// time.Time encoder. This keeps expected source values independent of the
// conversion currently under review. JSON uses version3 with one typed path or
// one announced Dynamic path, per the pinned official codec wire layout.
func approvedWrapAuditValue(family, child string, payload []byte) (string, []byte) {
	var p proto.Buffer
	switch family {
	case "Variant":
		p.PutUInt64(0)
		p.PutUInt8(0)
		p.PutRaw(payload)
		return "Variant(" + child + ", String)", p.Buf
	case "Dynamic":
		p.PutUInt64(3)
		p.PutUVarInt(1)
		p.PutString(child)
		p.PutUInt8(0)
		p.PutRaw(payload)
		return "Dynamic", p.Buf
	case "JSONTyped":
		p.PutUInt64(3)
		p.PutUVarInt(0)
		p.PutRaw(payload)
		return "JSON(a " + child + ")", p.Buf
	case "JSONDynamic":
		p.PutUInt64(3)
		p.PutUVarInt(1)
		p.PutString("a")
		p.PutUInt64(3)
		p.PutUVarInt(1)
		p.PutString(child)
		p.PutUInt8(0)
		p.PutRaw(payload)
		return "JSON", p.Buf
	}
	panic("unknown fixture wrapper")
}
func approvedExpectedWrapped(family, expected string) string {
	if family == "JSONTyped" || family == "JSONDynamic" {
		return `{"a":` + expected + `}`
	}
	return expected
}
func TestApprovedTypeRegressionWrappedDecimalExtremeScalesAndNulls(t *testing.T) {
	for _, width := range []struct{ p, bytes int }{{9, 4}, {18, 8}, {38, 16}, {76, 32}} {
		for _, scale := range []int{0, width.p} {
			child := fmt.Sprintf("Array(Nullable(Decimal(%d,%d)))", width.p, scale)
			var payload proto.Buffer
			payload.PutUInt64(4)
			payload.PutRaw([]byte{0, 0, 0, 1})
			for _, coefficient := range []int{1, -1, 0, 0} {
				b := make([]byte, width.bytes)
				if coefficient == 1 {
					b[0] = 1
				} else if coefficient == -1 {
					for i := range b {
						b[i] = 255
					}
				}
				payload.PutRaw(b)
			}
			one, zero := "1", "0"
			if scale > 0 {
				one = "0." + strings.Repeat("0", scale-1) + "1"
				zero = "0." + strings.Repeat("0", scale)
			}
			expected := fmt.Sprintf(`[%q,%q,%q,null]`, one, "-"+one, zero)
			for _, family := range []string{"Variant", "Dynamic", "JSONTyped", "JSONDynamic"} {
				t.Run(fmt.Sprintf("%s/%d/%d", family, width.p, scale), func(t *testing.T) {
					ty, wire := approvedWrapAuditValue(family, child, payload.Buf)
					got := approvedTypeDecode(t, ty, wire)
					raw, e := json.Marshal(got)
					if e != nil {
						t.Fatal(e)
					}
					want := approvedExpectedWrapped(family, expected)
					if string(raw) != want {
						t.Fatalf("wrapped decimal changed: %s != %s", raw, want)
					}
				})
			}
		}
	}
}
func TestApprovedTypeRegressionWrappedDatesFractionsAndTimezones(t *testing.T) {
	cases := []struct {
		ty    string
		ticks int64
		want  string
	}{{"DateTime64(0, 'UTC')", 10413791999, "2299-12-31 23:59:59"}, {"DateTime64(3, 'UTC')", 10413791999999, "2299-12-31 23:59:59.999"}, {"DateTime64(6, 'UTC')", 10413791999999999, "2299-12-31 23:59:59.999999"}, {"DateTime64(9, 'UTC')", 9223372036854775807, "2262-04-11 23:47:16.854775807"}, {"DateTime64(6, 'UTC')", -1, "1969-12-31 23:59:59.999999"}, {"DateTime64(3, 'UTC')", -2208988800000, "1900-01-01 00:00:00.000"}, {"DateTime64(6, 'Asia/Kathmandu')", 0, "1970-01-01 05:30:00.000000"}, {"DateTime64(0, 'Europe/Berlin')", 1711846799, "2024-03-31 01:59:59"}, {"DateTime64(0, 'Europe/Berlin')", 1711846800, "2024-03-31 03:00:00"}}
	for i, c := range cases {
		var p proto.Buffer
		p.PutInt64(c.ticks)
		for _, family := range []string{"Variant", "Dynamic", "JSONTyped", "JSONDynamic"} {
			t.Run(fmt.Sprintf("%d/%s", i, family), func(t *testing.T) {
				ty, wire := approvedWrapAuditValue(family, c.ty, p.Buf)
				got := approvedTypeDecode(t, ty, wire)
				raw, e := json.Marshal(got)
				if e != nil {
					t.Fatal(e)
				}
				value, _ := json.Marshal(c.want)
				want := approvedExpectedWrapped(family, string(value))
				if string(raw) != want {
					t.Fatalf("wrapped date changed: %s != %s", raw, want)
				}
			})
		}
	}
}
func TestApprovedTypeRegressionJSONMapDuplicatesWithDecimalAndUnsafeInt(t *testing.T) {
	for _, family := range []string{"JSONTyped", "JSONDynamic"} {
		var p proto.Buffer
		p.PutUInt64(2)
		p.PutString("k")
		p.PutString("k")
		p.PutInt64(9007199254740993)
		p.PutInt64(-9007199254740993)
		ty, wire := approvedWrapAuditValue(family, "Map(String, Int64)", p.Buf)
		got := approvedTypeDecode(t, ty, wire)
		raw, e := json.Marshal(got)
		if e != nil {
			t.Fatal(e)
		}
		want := `{"a":[["k","9007199254740993"],["k","-9007199254740993"]]}`
		if string(raw) != want {
			t.Errorf("%s duplicate keys/integer safety changed: %s", family, raw)
		}
	}
}

func TestApprovedTypeRegressionWrappedWideIntegerLimits(t *testing.T) {
	for _, c := range []struct {
		ty       string
		width    int
		negative bool
		want     string
	}{{"Int128", 16, true, "-170141183460469231731687303715884105728"}, {"UInt128", 16, false, "340282366920938463463374607431768211455"}, {"Int256", 32, true, "-57896044618658097711785492504343953926634992332820282019728792003956564819968::Int256"}, {"UInt256", 32, false, "115792089237316195423570985008687907853269984665640564039457584007913129639935::UInt256"}} {
		payload := bytes.Repeat([]byte{255}, c.width)
		if c.negative {
			clear(payload)
			payload[len(payload)-1] = 128
		}
		for _, family := range []string{"Variant", "Dynamic", "JSONTyped", "JSONDynamic"} {
			t.Run(family+"/"+c.ty, func(t *testing.T) {
				ty, wire := approvedWrapAuditValue(family, c.ty, payload)
				got := approvedTypeDecode(t, ty, wire)
				raw, e := json.Marshal(got)
				if e != nil {
					t.Fatal(e)
				}
				v, _ := json.Marshal(c.want)
				want := approvedExpectedWrapped(family, string(v))
				if string(raw) != want {
					t.Fatalf("wide integer changed: %s != %s", raw, want)
				}
			})
		}
	}
}
func TestApprovedTypeRegressionWrappedTime64Fractions(t *testing.T) {
	for _, scale := range []int{0, 3, 6, 9} {
		var p proto.Buffer
		p.PutInt64(-1)
		expected := "-00:00:01"
		if scale > 0 {
			expected = "-00:00:00." + strings.Repeat("0", scale-1) + "1"
		}
		for _, family := range []string{"Variant", "Dynamic", "JSONTyped", "JSONDynamic"} {
			t.Run(fmt.Sprintf("%s/%d", family, scale), func(t *testing.T) {
				ty, wire := approvedWrapAuditValue(family, fmt.Sprintf("Time64(%d)", scale), p.Buf)
				raw, e := json.Marshal(approvedTypeDecode(t, ty, wire))
				if e != nil {
					t.Fatal(e)
				}
				v, _ := json.Marshal(expected)
				want := approvedExpectedWrapped(family, string(v))
				if string(raw) != want {
					t.Fatalf("signed time fraction changed: %s != %s", raw, want)
				}
			})
		}
	}
}
func TestApprovedTypeRegressionJSONStringEncodingRetainsPrecisionText(t *testing.T) {
	text := `{"amount":0.000001,"wide":9007199254740993,"zeros":0.010000}`
	var p proto.Buffer
	p.PutUInt64(1)
	p.PutString(text)
	got := approvedTypeDecode(t, "JSON", p.Buf)
	if got != text {
		t.Fatalf("JSON text mode changed: %#v", got)
	}
}

func TestApprovedTypeRegressionLegacyJSONSharedOverflowCannotSucceedAsEmptyObject(t *testing.T) {
	var p proto.Buffer
	p.PutUInt64(0)
	p.PutUVarInt(0)
	p.PutUVarInt(0)
	p.PutUInt64(1)
	p.PutString("shared.path")
	p.PutString("not-certified-shared-binary-payload")
	r := newNativeResult(time.UTC)
	var b proto.Block
	e := b.DecodeBlock(proto.NewReader(bytes.NewReader(encodedNativeBlock(t, rawNativeInput{ty: "JSON", rows: 1, data: p.Buf}))), proto.Version, r)
	if e == nil {
		raw, _ := json.Marshal(r.Row(0))
		t.Fatalf("unsupported or incomplete shared overflow cannot report success: %s", raw)
	}
}

func TestApprovedTypeRegressionDateTime64SignedTicksPrecisionAndZones(t *testing.T) {
	cases := []struct {
		ty    string
		ticks int64
		want  string
	}{
		{"DateTime64(0,'UTC')", 10413791999, "2299-12-31 23:59:59"},
		{"DateTime64(6,'UTC')", 10413791999999999, "2299-12-31 23:59:59.999999"},
		{"DateTime64(6,'UTC')", -2208988800000000, "1900-01-01 00:00:00.000000"},
		{"DateTime64(3,'UTC')", -1, "1969-12-31 23:59:59.999"},
		{"DateTime64(9,'UTC')", 9223372036854775807, "2262-04-11 23:47:16.854775807"},
		{"DateTime64(6,'Asia/Jerusalem')", 0, "1970-01-01 02:00:00.000000"},
	}
	for _, c := range cases {
		var p proto.Buffer
		p.PutInt64(c.ticks)
		if got := approvedTypeDecode(t, c.ty, p.Buf); got != c.want {
			t.Fatal(c, got)
		}
	}
}
