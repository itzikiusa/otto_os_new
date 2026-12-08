package sqlutil

import "math"

func FloatToJSON(value *float64) any {
	switch {
	case value == nil:
		return nil
	case math.IsNaN(*value):
		return "NaN"
	case math.IsInf(*value, 1):
		return "Infinity"
	case math.IsInf(*value, -1):
		return "-Infinity"
	default:
		return *value
	}
}
