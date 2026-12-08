package rustfloat

import "math"

// Max matches the current source Rust f64::max bit behavior, including finite
// operands winning over NaN, both NaNs selecting and quieting the first payload,
// and mixed signed zeros producing positive zero. The 256-pair source oracle
// covers both argument orders and signaling/quiet signed NaN payloads.
func Max(a, b float64) float64 {
	if math.IsNaN(a) {
		if math.IsNaN(b) {
			return math.Float64frombits(math.Float64bits(a) | uint64(1<<51))
		}
		return b
	}
	if math.IsNaN(b) {
		return a
	}
	return math.Max(a, b)
}
