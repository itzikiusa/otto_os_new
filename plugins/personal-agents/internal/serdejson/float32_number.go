package serdejson

import (
	"bytes"
	"strconv"
	"strings"
)

// ParseFloat32Number applies serde_json151's non-float_roundtrip numeric
// deserializer followed by serde's f32 visitor. Integer ParserNumbers cast
// directly to f32; routing them through f64 first can double-round. Floating
// ParserNumbers retain the existing source parse arithmetic before the cast.
// This accepts one JSON number, with optional JSON whitespace, not strings.
func ParseFloat32Number(raw []byte) (float32, error) {
	n, e := NormalizeNumber(string(bytes.Trim(raw, " \r\n\t")))
	if e != nil {
		return 0, e
	}
	s := string(n)
	if !strings.ContainsAny(s, ".eE") {
		if u, e := strconv.ParseUint(s, 10, 64); e == nil {
			return float32(u), nil
		}
		if i, e := strconv.ParseInt(s, 10, 64); e == nil {
			return float32(i), nil
		}
	}
	f, e := strconv.ParseFloat(s, 64)
	if e != nil {
		return 0, e
	}
	return float32(f), nil
}
