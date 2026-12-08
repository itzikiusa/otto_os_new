package postgres

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
	"math"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/jackc/pgx/v5/pgtype"
)

func quoteIdent(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }

func searchPathSQL(schema *string) string {
	if schema == nil {
		return "RESET search_path"
	}
	return "SET search_path TO " + quoteIdent(*schema)
}

func sessionSetupSQL(schema *string, timeout *uint64) string {
	cap := "RESET statement_timeout"
	if timeout != nil {
		cap = fmt.Sprintf("SET statement_timeout = %d", *timeout)
	}
	return searchPathSQL(schema) + "; " + cap + "; SELECT pg_backend_pid()"
}

func governedBeginSQL(schema *string, timeout *uint64) string {
	sql := "BEGIN READ ONLY; " + searchPathSQL(schema)
	if timeout != nil && *timeout > 0 {
		sql += fmt.Sprintf("; SET LOCAL statement_timeout = %d", *timeout)
	}
	return sql
}

func moneyString(cents int64) string {
	sign := ""
	var absolute uint64
	if cents < 0 {
		sign = "-"
		absolute = uint64(-(cents + 1)) + 1
	} else {
		absolute = uint64(cents)
	}
	return fmt.Sprintf("%s%d.%02d", sign, absolute/100, absolute%100)
}

func intervalString(value pgtype.Interval) string {
	var out strings.Builder
	out.WriteByte('P')
	if value.Months != 0 {
		fmt.Fprintf(&out, "%dM", value.Months)
	}
	if value.Days != 0 {
		fmt.Fprintf(&out, "%dD", value.Days)
	}
	if value.Microseconds != 0 || value.Months == 0 && value.Days == 0 {
		out.WriteByte('T')
		out.WriteString(strconv.FormatFloat(float64(value.Microseconds)/1_000_000, 'f', -1, 64))
		out.WriteByte('S')
	}
	return out.String()
}

func rawFallback(raw []byte) any {
	if raw == nil {
		return nil
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func chronoTime(value time.Time, date, zone bool) string {
	base := "15:04:05"
	if date {
		base = "2006-01-02 15:04:05"
		if zone {
			base = "2006-01-02T15:04:05"
		}
	}
	out := value.Format(base)
	if date && value.Year() > 9999 {
		out = "+" + out
	}
	if ns := value.Nanosecond(); ns != 0 {
		digits := 9
		if ns%1_000_000 == 0 {
			digits = 3
		} else if ns%1000 == 0 {
			digits = 6
		}
		out += "." + fmt.Sprintf("%09d", ns)[:digits]
	}
	if zone {
		out += value.Format("-07:00")
	}
	return out
}

// normalizeNative mirrors the source scalar/array distinction: scalar INT8s
// beyond JavaScript's exact range become digit strings; array INT8s stay exact
// JSON number tokens. The wire OID, never a textual guess, selects each codec.
func normalizeNative(value any, oid uint32, scalar bool) any {
	switch value := value.(type) {
	case int64:
		if scalar && (value > 9007199254740991 || value < -9007199254740991) {
			return strconv.FormatInt(value, 10)
		}
		return value
	case float32:
		return normalizeNative(float64(value), oid, scalar)
	case float64:
		if scalar {
			return sqlutil.FloatToJSON(&value)
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil
		}
		return value
	case pgtype.Numeric:
		out, err := value.Value()
		if err == nil {
			return out
		}
		return nil
	case pgtype.Interval:
		if !value.Valid {
			return nil
		}
		return intervalString(value)
	case pgtype.Time:
		if !value.Valid {
			return nil
		}
		return chronoTime(time.Unix(0, value.Microseconds*1000).UTC(), false, false)
	case time.Time:
		if oid == pgtype.DateOID {
			date := value.Format("2006-01-02")
			if value.Year() > 9999 {
				date = "+" + date
			}
			return date
		}
		return chronoTime(value.UTC(), true, oid == pgtype.TimestamptzOID)
	case [16]byte:
		out, _ := (pgtype.UUID{Bytes: value, Valid: true}).Value()
		return out
	case []byte:
		return base64.StdEncoding.EncodeToString(value)
	case netip.Prefix:
		return value.String()
	case net.HardwareAddr:
		return strings.ToUpper(value.String())
	case []any:
		out := make([]any, len(value))
		for i, v := range value {
			out[i] = normalizeNative(v, 0, false)
		}
		return out
	default:
		return value
	}
}

func decodeCell(types *pgtype.Map, oid uint32, format int16, raw []byte) (any, error) {
	if raw == nil {
		return nil, nil
	}
	switch oid {
	case pgtype.NumericOID, pgtype.BitOID, pgtype.VarbitOID:
		if format == pgtype.BinaryFormatCode {
			decode := numericText
			if oid != pgtype.NumericOID {
				decode = bitText
			}
			if value, ok := decode(raw); ok {
				return value, nil
			}
		}
		return rawFallback(raw), nil
	}
	if oid == pgtype.JSONOID || oid == pgtype.JSONBOID {
		body := raw
		if oid == pgtype.JSONBOID && format == pgtype.BinaryFormatCode {
			if len(raw) == 0 || raw[0] != 1 {
				return rawFallback(raw), nil
			}
			body = raw[1:]
		}
		if _, e := serdejson.ParseValue(body); e != nil {
			return rawFallback(raw), nil
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		var out any
		if decoder.Decode(&out) == nil {
			return out, nil
		}
		return rawFallback(raw), nil
	}
	// MONEY has no builtin pgx codec; the native binary representation is int64 cents.
	if oid == 790 && format == pgtype.BinaryFormatCode && len(raw) == 8 {
		return moneyString(int64(binary.BigEndian.Uint64(raw))), nil
	}
	switch oid {
	case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID, pgtype.BoolOID, pgtype.Float4OID, pgtype.Float8OID, pgtype.TextOID, pgtype.VarcharOID, pgtype.BPCharOID, pgtype.NameOID, pgtype.UnknownOID, pgtype.TimestampOID, pgtype.TimestamptzOID, pgtype.DateOID, pgtype.TimeOID, pgtype.UUIDOID, pgtype.IntervalOID, pgtype.InetOID, pgtype.CIDROID, pgtype.MacaddrOID, pgtype.ByteaOID,
		pgtype.TextArrayOID, pgtype.VarcharArrayOID, pgtype.BPCharArrayOID, pgtype.NameArrayOID, pgtype.Int8ArrayOID, pgtype.Int4ArrayOID, pgtype.Float8ArrayOID, pgtype.BoolArrayOID, pgtype.UUIDArrayOID:
	default:
		return rawFallback(raw), nil
	}
	typ, ok := types.TypeForOID(oid)
	if !ok {
		return rawFallback(raw), nil
	}
	// The Rust cascade supports only these concrete Vec<T> branches. Other
	// array types, NULL elements and multidimensional arrays fail checked Vec<T>
	// decoding there and reach its UTF-8/base64 raw fallback.
	if _, array := typ.Codec.(*pgtype.ArrayCodec); array {
		switch oid {
		case pgtype.TextArrayOID, pgtype.VarcharArrayOID, pgtype.BPCharArrayOID, pgtype.NameArrayOID, pgtype.Int8ArrayOID, pgtype.Int4ArrayOID, pgtype.Float8ArrayOID, pgtype.BoolArrayOID, pgtype.UUIDArrayOID:
		default:
			return rawFallback(raw), nil
		}
		if format == pgtype.BinaryFormatCode && len(raw) >= 4 && (binary.BigEndian.Uint32(raw[:4]) > 1 || binary.BigEndian.Uint32(raw[:4]) == 1 && len(raw) >= 20 && binary.BigEndian.Uint32(raw[16:20]) != 1) {
			return rawFallback(raw), nil
		}
	}
	value, err := typ.Codec.DecodeValue(types, oid, format, raw)
	if err != nil {
		return rawFallback(raw), nil
	}
	if _, ok := value.(pgtype.InfinityModifier); ok {
		return rawFallback(raw), nil
	}
	if array, ok := value.([]any); ok {
		for _, v := range array {
			if v == nil {
				return rawFallback(raw), nil
			}
		}
	}
	if t, ok := value.(time.Time); ok && (t.Year() < -262143 || t.Year() > 262142) {
		return rawFallback(raw), nil
	}
	return normalizeNative(value, oid, true), nil
}
