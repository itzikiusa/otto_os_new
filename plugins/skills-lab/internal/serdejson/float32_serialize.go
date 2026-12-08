package serdejson

import (
	"math"
	"strconv"
	"strings"
)

// zmij1.0.23 FloatTraits<f32>::FIXED_DEC_EXP is -6..=12; it is
// deliberately different from the f64 formatter and serde Value widening.
func MarshalFloat32(v float32) []byte {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		return []byte("null")
	}
	scientific := strconv.FormatFloat(float64(v), 'e', -1, 32)
	i := strings.IndexByte(scientific, 'e')
	exp, _ := strconv.Atoi(scientific[i+1:])
	if exp >= -6 && exp <= 12 {
		fixed := strconv.FormatFloat(float64(v), 'f', -1, 32)
		if !strings.ContainsRune(fixed, '.') {
			fixed += ".0"
		}
		return []byte(fixed)
	}
	s := strconv.Itoa(exp)
	if exp >= 0 {
		s = "+" + s
	}
	return []byte(scientific[:i] + "e" + s)
}
