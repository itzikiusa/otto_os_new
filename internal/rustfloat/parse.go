// Package rustfloat implements Rust str::parse::<f64> syntax and result rules.
// It is distinct from Serde JSON number parsing and never trims input.
package rustfloat

import (
	"math"
	"strconv"
)

// Parse returns the Rust f64 value, including signed NaN and infinities, or
// false for invalid syntax. Overflow/underflow are successful infinity/zero.
func Parse(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	i := 0
	negative := false
	if s[0] == '+' || s[0] == '-' {
		negative = s[0] == '-'
		i++
		if i == len(s) {
			return 0, false
		}
	}
	lower := asciiLower(s[i:])
	switch lower {
	case "inf", "infinity":
		v := math.Inf(1)
		if negative {
			v = math.Inf(-1)
		}
		return v, true
	case "nan":
		bits := uint64(0x7ff8000000000000)
		if negative {
			bits |= 1 << 63
		}
		v := math.Float64frombits(bits)
		return v, true
	}
	digits := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
		digits++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return 0, false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == start {
			return 0, false
		}
	}
	if i != len(s) {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if n, ok := err.(*strconv.NumError); !ok || n.Err != strconv.ErrRange {
			return 0, false
		}
	}
	return v, true
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
