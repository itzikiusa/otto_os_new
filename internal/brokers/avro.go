package brokers

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hamba/avro/v2"
	"otto/internal/orderedjson"
)

// ParsedAvroSchema owns one schema's name cache and source logical annotations.
// A fresh cache prevents another registry schema from defining its references.
type ParsedAvroSchema struct {
	schema     avro.Schema
	logical    map[avro.Schema]string
	emptyEnums map[avro.Schema]bool
}

func ParseAvroSchema(schemaJSON string) (*ParsedAvroSchema, error) {
	raw, e := orderedjson.Decode([]byte(schemaJSON))
	if e != nil {
		return nil, errors.New("Failed to parse schema from JSON")
	}
	normalized, changed := normalizeAvroEmptyEnums(raw)
	if changed {
		b, err := orderedjson.Marshal(normalized)
		if err != nil {
			return nil, err
		}
		schemaJSON = string(b)
	}
	s, e := avro.ParseWithCache(schemaJSON, "", &avro.SchemaCache{})
	if e != nil {
		if name, ok := raw.(string); ok {
			return nil, fmt.Errorf("Unknown primitive type: %s", name)
		}
		if object, ok := raw.(*orderedjson.Object); ok {
			typ, _ := object.Get("type")
			size, _ := object.Get("size")
			if typ == "fixed" {
				if n, ok := size.(json.Number); ok {
					if i, e := n.Int64(); e == nil && i < 0 {
						return nil, fmt.Errorf("Fixed schema `size` value must be a positive integer: %s", n)
					}
				}
			}
		}
		return nil, sourceAvroSchemaError(raw, e)
	}
	out := &ParsedAvroSchema{schema: s, logical: map[avro.Schema]string{}, emptyEnums: map[avro.Schema]bool{}}
	out.annotate(s, raw, map[avro.Schema]bool{})
	return out, nil
}
func (s *ParsedAvroSchema) annotate(schema avro.Schema, raw any, seen map[avro.Schema]bool) {
	if seen[schema] {
		return
	}
	seen[schema] = true
	o, _ := raw.(*orderedjson.Object)
	if o != nil {
		if schema.Type() == avro.Enum {
			if symbols, ok := o.Get("symbols"); ok {
				if list, ok := symbols.([]any); ok && len(list) == 0 {
					s.emptyEnums[schema] = true
				}
			}
		}
		v, _ := o.Get("logicalType")
		if name, ok := v.(string); ok {
			if logical, ok := schema.(avro.LogicalTypeSchema); ok && logical.Logical() != nil {
				s.logical[schema] = string(logical.Logical().Type())
			}
			switch name {
			case "timestamp-nanos", "local-timestamp-nanos":
				if schema.Type() == avro.Long {
					s.logical[schema] = name
				}
			case "uuid":
				if schema.Type() == avro.String || schema.Type() == avro.Bytes || (schema.Type() == avro.Fixed && schema.(*avro.FixedSchema).Size() == 16) {
					s.logical[schema] = name
				}
			case "big-decimal":
				if schema.Type() == avro.Bytes {
					s.logical[schema] = name
				}
			}
		}
	}
	switch v := schema.(type) {
	case *avro.RecordSchema:
		if o == nil {
			return
		}
		fields, _ := o.Get("fields")
		list, _ := fields.([]any)
		for i, field := range v.Fields() {
			if i >= len(list) {
				break
			}
			if node, ok := list[i].(*orderedjson.Object); ok {
				typ, _ := node.Get("type")
				s.annotate(field.Type(), typ, seen)
			}
		}
	case *avro.ArraySchema:
		if o != nil {
			typ, _ := o.Get("items")
			s.annotate(v.Items(), typ, seen)
		}
	case *avro.MapSchema:
		if o != nil {
			typ, _ := o.Get("values")
			s.annotate(v.Values(), typ, seen)
		}
	case *avro.UnionSchema:
		list, _ := raw.([]any)
		if list == nil && o != nil {
			typ, _ := o.Get("type")
			list, _ = typ.([]any)
		}
		for i, typ := range v.Types() {
			if i < len(list) {
				s.annotate(typ, list[i], seen)
			}
		}
	}
}
func AvroToJSON(schemaJSON string, body []byte) (any, error) {
	s, e := ParseAvroSchema(schemaJSON)
	if e != nil {
		return nil, e
	}
	return AvroToJSONWith(s, body)
}
func AvroToJSONWith(s *ParsedAvroSchema, body []byte) (any, error) {
	if s == nil {
		return nil, errors.New("nil Avro schema")
	}
	v, _, e := s.decode(body)
	return v, e
}
func decodeAvroDatum(schemaJSON string, body []byte) (any, uint64, error) {
	s, e := ParseAvroSchema(schemaJSON)
	if e != nil {
		return nil, 0, e
	}
	return s.decode(body)
}
func (s *ParsedAvroSchema) decode(body []byte) (any, uint64, error) {
	c := newAvroCursor(body)
	v, e := s.read(c, s.schema)
	if e != nil {
		return nil, uint64(c.pos), e
	}
	return projectAvroValue(v), uint64(c.pos), nil
}
