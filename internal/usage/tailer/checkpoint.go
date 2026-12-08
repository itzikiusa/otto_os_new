package tailer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
)

func checkpointSchema() serdejson.Schema {
	usage := usageSchema()
	line := serdejson.Schema{Name: "ClaudeLine", Fields: []serdejson.Field{{Name: "usage", Kind: serdejson.Struct, Schema: &usage, Required: true}, {Name: "dedup_key", Kind: serdejson.String, Nullable: true}, {Name: "timestamp", Kind: serdejson.String, Nullable: true}, {Name: "complete", Kind: serdejson.Bool, Required: true}}}
	held := serdejson.Schema{Name: "HeldResponse", Fields: []serdejson.Field{{Name: "key", Kind: serdejson.String, Required: true}, {Name: "line", Kind: serdejson.Struct, Schema: &line, Required: true}, {Name: "start_offset", Kind: serdejson.Uint64, Required: true}}}
	meta := serdejson.Schema{Name: "CodexMeta", Fields: []serdejson.Field{{Name: "session_id", Kind: serdejson.String, Nullable: true}, {Name: "cwd", Kind: serdejson.String, Nullable: true}, {Name: "model", Kind: serdejson.String, Nullable: true}}}
	tuple := func(raw json.RawMessage) error {
		if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
			return fmt.Errorf("invalid type, expected a tuple of size 2")
		}
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return err
		}
		if len(values) != 2 {
			return fmt.Errorf("invalid length %d, expected a tuple of size 2", len(values))
		}
		for _, v := range values {
			if err := json.Unmarshal(v, new(string)); err != nil || bytes.Equal(v, []byte("null")) {
				return fmt.Errorf("invalid type, expected a string")
			}
		}
		return nil
	}
	return serdejson.Schema{Name: "UsageCheckpoint", Fields: []serdejson.Field{
		{Name: "held", Kind: serdejson.Map, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &held}},
		{Name: "held_attr", Kind: serdejson.Map, Required: true, Element: &serdejson.Field{Kind: serdejson.Value, Validate: tuple}},
		{Name: "codex_meta", Kind: serdejson.Map, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &meta}},
		{Name: "held_providers", Kind: serdejson.Map, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	}}
}

func normalizeCheckpointValue(key string, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	for _, field := range checkpointSchema().Fields {
		if field.Name == key {
			return normalizeCheckpointField(raw, field)
		}
	}
	return nil, fmt.Errorf("unknown checkpoint field %s", key)
}
func normalizeCheckpointField(raw json.RawMessage, field serdejson.Field) (json.RawMessage, error) {
	if field.Nullable && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return raw, nil
	}
	switch field.Kind {
	case serdejson.Struct:
		fields, err := serdejson.Parse(raw, *field.Schema)
		if err != nil {
			return nil, err
		}
		for _, child := range field.Schema.Fields {
			if v, ok := fields[child.Name]; ok {
				v, e := normalizeCheckpointField(v, child)
				if e != nil {
					return nil, e
				}
				fields[child.Name] = v
			}
		}
		return json.Marshal(fields)
	case serdejson.Map:
		entries, err := serdejson.ParseMap(raw, *field.Element)
		if err != nil {
			return nil, err
		}
		for key, value := range entries {
			v, e := normalizeCheckpointField(value, *field.Element)
			if e != nil {
				return nil, e
			}
			entries[key] = v
		}
		return json.Marshal(entries)
	}
	return raw, nil
}
