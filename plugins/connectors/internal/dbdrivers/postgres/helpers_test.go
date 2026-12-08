package postgres

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func ptr[T any](v T) *T { return &v }

func TestSessionSetupPreservesExplicitScopeTimeoutAndOnePIDRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		schema  *string
		timeout *uint64
		want    string
	}{
		{ptr("shop"), ptr(uint64(5000)), `SET search_path TO "shop"; SET statement_timeout = 5000; SELECT pg_backend_pid()`},
		{nil, nil, `RESET search_path; RESET statement_timeout; SELECT pg_backend_pid()`},
		{ptr(`a"; DROP SCHEMA z;--`), nil, `SET search_path TO "a""; DROP SCHEMA z;--"; RESET statement_timeout; SELECT pg_backend_pid()`},
	} {
		if got := sessionSetupSQL(tc.schema, tc.timeout); got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
	if got := governedBeginSQL(ptr("shop"), ptr(uint64(250))); got != `BEGIN READ ONLY; SET search_path TO "shop"; SET LOCAL statement_timeout = 250` {
		t.Fatal(got)
	}
	if got := governedBeginSQL(nil, ptr(uint64(0))); got != `BEGIN READ ONLY; RESET search_path` {
		t.Fatal(got)
	}
}

func TestMoneyAndIntervalPreserveSignScaleAndIndependentUnits(t *testing.T) {
	for _, tc := range []struct {
		input int64
		want  string
	}{{1234, "12.34"}, {-5, "-0.05"}, {0, "0.00"}, {100, "1.00"}, {math.MinInt64, "-92233720368547758.08"}} {
		if got := moneyString(tc.input); got != tc.want {
			t.Errorf("%d: got %q want %q", tc.input, got, tc.want)
		}
	}
	for _, tc := range []struct {
		input pgtype.Interval
		want  string
	}{
		{pgtype.Interval{Months: 1, Days: 2, Microseconds: 3500000, Valid: true}, "P1M2DT3.5S"},
		{pgtype.Interval{Microseconds: 90000000, Valid: true}, "PT90S"},
		{pgtype.Interval{Valid: true}, "PT0S"},
		{pgtype.Interval{Months: -1, Days: 2, Microseconds: -500000, Valid: true}, "P-1M2DT-0.5S"},
	} {
		if got := intervalString(tc.input); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
}

func TestCellDecoderPreservesNativeValuesAndUnknownNonNullCells(t *testing.T) {
	types := pgtype.NewMap()
	for _, tc := range []struct {
		oid  uint32
		raw  []byte
		want any
	}{
		{pgtype.Int8OID, []byte("9007199254740993"), "9007199254740993"},
		{pgtype.Int8OID, []byte("42"), int64(42)},
		{pgtype.Int2OID, []byte("12"), int16(12)},
		{pgtype.Int4OID, []byte("12"), int32(12)},
		{pgtype.NumericOID, []byte("12345678901234567890.1234500"), "12345678901234567890.1234500"},
		{pgtype.BoolOID, []byte("t"), true},
		{pgtype.Float8OID, []byte("NaN"), "NaN"},
		{pgtype.Float4OID, []byte("1.5"), float64(1.5)},
		{pgtype.Float8OID, []byte("1.5"), float64(1.5)},
		{pgtype.TextOID, []byte("text"), "text"},
		{pgtype.VarcharOID, []byte("text"), "text"},
		{pgtype.BPCharOID, []byte("text"), "text"},
		{pgtype.NameOID, []byte("name"), "name"},
		{pgtype.TimestampOID, []byte("2026-01-02 03:04:05.123456"), "2026-01-02 03:04:05.123456"},
		{pgtype.TimestamptzOID, []byte("2026-01-02 05:04:05.123456+02"), "2026-01-02T03:04:05.123456+00:00"},
		{pgtype.DateOID, []byte("2026-01-02"), "2026-01-02"},
		{pgtype.TimeOID, []byte("03:04:05.123456"), "03:04:05.123456"},
		{pgtype.ByteaOID, []byte(`\x0001ff`), "AAH/"},
		{pgtype.UUIDOID, []byte("123e4567-e89b-12d3-a456-426614174000"), "123e4567-e89b-12d3-a456-426614174000"},
		{pgtype.InetOID, []byte("192.0.2.1/24"), "192.0.2.1/24"},
		{pgtype.MacaddrOID, []byte("aa:bb:cc:dd:ee:ff"), "AA:BB:CC:DD:EE:FF"},
		{999999, []byte("enum-label"), "enum-label"},
		{999999, []byte{0xff, 0xfe}, "//4="},
		{pgtype.TextOID, nil, nil},
	} {
		got, err := decodeCell(types, tc.oid, pgtype.TextFormatCode, tc.raw)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("oid %d got %#v err %v want %#v", tc.oid, got, err, tc.want)
		}
	}
	got, err := decodeCell(types, pgtype.JSONBOID, pgtype.TextFormatCode, []byte(`{"n":9007199254740993,"a":[null,true]}`))
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(got)
	if string(encoded) != `{"a":[null,true],"n":9007199254740993}` {
		t.Fatalf("JSON precision changed: %s", encoded)
	}
}

func TestBinaryDecoderUsesWireOIDAndPreservesArrayElementDigits(t *testing.T) {
	types := pgtype.NewMap()
	for _, tc := range []struct {
		oid         uint32
		value, want any
	}{
		{pgtype.Int4OID, int32(-12), int32(-12)},
		{pgtype.Int8OID, int64(math.MinInt64), "-9223372036854775808"},
		{pgtype.Int8ArrayOID, []int64{1, 9007199254740993}, []any{int64(1), int64(9007199254740993)}},
		{pgtype.Int4ArrayOID, []int32{1, 2}, []any{int32(1), int32(2)}},
		{pgtype.TextArrayOID, []string{"a", "b"}, []any{"a", "b"}},
		{pgtype.IntervalOID, pgtype.Interval{Months: 1, Days: 2, Microseconds: 3500000, Valid: true}, "P1M2DT3.5S"},
	} {
		raw, err := types.Encode(tc.oid, pgtype.BinaryFormatCode, tc.value, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeCell(types, tc.oid, pgtype.BinaryFormatCode, raw)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("oid %d got %#v err %v want %#v", tc.oid, got, err, tc.want)
		}
	}
}
