package serdejson

import "math"

// MarshalFloat64 matches serde_json1.0.151's f64 serializer: finite values use
// its pinned zmij formatter; nonfinite values serialize as JSON null. This is
// deliberately separate from NormalizeNumber's JSON parsing arithmetic.
func MarshalFloat64(value float64) []byte {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return []byte("null")
	}
	return []byte(formatFloat(value))
}
