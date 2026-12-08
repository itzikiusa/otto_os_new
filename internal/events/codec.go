package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// List keeps a Rust Vec's empty-array representation for an uninitialized Go
// slice. Optional vectors are *List, retaining None versus Some(empty).
type List[T any] []T

func (v List[T]) MarshalJSON() ([]byte, error) {
	if v == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]T(v))
}

// Float64 preserves serde_json's f64 number representation, including its null
// serialization for non-finite values. Decoding null into f64 is still invalid.
type Float64 float64

func (v Float64) MarshalJSON() ([]byte, error) {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return []byte(s), nil
}
func (v *Float64) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("f64 cannot be null")
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err != nil {
		return err
	}
	*v = Float64(number)
	return nil
}

func marshalTagged(tag string, value any) ([]byte, error) {
	fields, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	name, _ := json.Marshal(tag)
	result := append([]byte(`{"type":`), name...)
	if len(fields) > 2 {
		result = append(result, ',')
		result = append(result, fields[1:]...)
	} else {
		result = append(result, '}')
	}
	return result, nil
}

func clonePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
func cloneRaw(value json.RawMessage) json.RawMessage { return append(json.RawMessage(nil), value...) }
func cloneRawPointer(value *json.RawMessage) *json.RawMessage {
	if value == nil {
		return nil
	}
	copy := cloneRaw(*value)
	return &copy
}
func cloneList[T any](value List[T], clone func(T) T) List[T] {
	copy := make(List[T], len(value))
	for i, item := range value {
		copy[i] = clone(item)
	}
	return copy
}
func cloneListPointer[T any](value *List[T], clone func(T) T) *List[T] {
	if value == nil {
		return nil
	}
	copy := cloneList(*value, clone)
	return &copy
}

func objectFields(raw []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("expected event object")
	}
	return fields, nil
}
func validateFields(fields map[string]json.RawMessage, required, nonNull []string) error {
	for _, name := range required {
		if _, ok := fields[name]; !ok {
			return fmt.Errorf("missing required field %q", name)
		}
	}
	for _, name := range nonNull {
		if raw, ok := fields[name]; ok && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("field %q cannot be null", name)
		}
	}
	return nil
}

func decodeRecord(raw []byte, target any, required, nonNull []string) error {
	fields, err := objectFields(raw)
	if err != nil {
		return err
	}
	if err := validateFields(fields, required, nonNull); err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}
