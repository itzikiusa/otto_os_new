package orderedjson

import (
	"bytes"
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-personal-agents/internal/serdejson"
)

// ExactNumber is an explicitly selected finite source-accepted JSON number's
// original token. Default Decode/Marshal numeric behavior remains unchanged.
// In particular fixed-point transfer values must not pass through f64 again.
type ExactNumber string

func (n ExactNumber) MarshalJSON() ([]byte, error) {
	if _, err := serdejson.NormalizeNumber(string(n)); err != nil {
		return nil, err
	}
	return []byte(n), nil
}

// DecodeExactNumbers uses the same source acceptance, depth, Unicode and ordered
// duplicate-key materialization as Decode. Only numeric representation differs.
// Callers must opt in; ordinary request/import source JSON keeps Decode semantics.
func DecodeExactNumbers(raw []byte) (any, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return readWithNumber(decoder, func(n json.Number) (any, error) {
		return ExactNumber(n), nil
	})
}
