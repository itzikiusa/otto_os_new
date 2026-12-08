package brokers

import (
	"encoding/base64"
	"fmt"
	"math"
	"math/big"
	"otto/internal/orderedjson"
)

// Keep logical variants until projection: source avro_to_json matches Value,
// not its schema or a library's date/time conversion.
type avroNanosValue struct {
	Value int64
	Local bool
}
type avroDecimalValue []byte
type avroBigDecimalValue struct {
	Coefficient *big.Int
	Scale       int64
}
type avroDurationValue [3]uint32

func projectAvroValue(value any) any {
	switch v := value.(type) {
	case avroNanosValue:
		if v.Local {
			return fmt.Sprintf("LocalTimestampNanos(%d)", v.Value)
		}
		return fmt.Sprintf("TimestampNanos(%d)", v.Value)
	case avroDecimalValue:
		return decimalDebug(v)
	case avroBigDecimalValue:
		return bigDecimalDebug(v.Coefficient, v.Scale)
	case avroDurationValue:
		return durationDebug(v[0], v[1], v[2])
	case []byte:
		return base64.StdEncoding.EncodeToString(v)
	case float32:
		return projectAvroValue(float64(v))
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
		return v
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = projectAvroValue(x)
		}
		return out
	case *orderedjson.Object:
		out := orderedjson.New()
		v.Range(func(k string, x any) bool { out.Set(k, projectAvroValue(x)); return true })
		return out
	default:
		return value
	}
}
