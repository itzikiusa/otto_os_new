package brokers

import (
	"errors"
	"otto/internal/serdejson"
)

// WireValue exposes the source typed Serde visitor directly. Calling through
// encoding/json would first impose Go's unrelated nesting and Unicode rules on
// fields that Serde deliberately ignores.
type WireValue interface{ UnmarshalJSON([]byte) error }

func WireField(value WireValue) serdejson.Field {
	return serdejson.Field{Decode: func(raw []byte) (int, *serdejson.Error) {
		if err := value.UnmarshalJSON(raw); err != nil {
			var source *serdejson.Error
			if errors.As(err, &source) {
				return len(raw), source
			}
			return len(raw), &serdejson.Error{Category: serdejson.Data, Message: err.Error()}
		}
		return len(raw), nil
	}}
}
