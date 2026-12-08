package activitymodel

import (
	"encoding/json"
	"otto/internal/serdejson"
)

func clonePointer[T any](v *T) *T {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}
func cloneRawPointer(v *json.RawMessage) *json.RawMessage {
	if v == nil {
		return nil
	}
	c := append(json.RawMessage{}, (*v)...)
	return &c
}
func decodeRecord(raw []byte, target any, required, nonNull []string) error {
	name := "TrailEvent"
	fields := []string{"id", "session_id", "workspace_id", "ts", "source", "kind", "level", "summary", "detail"}
	// The caller's concrete payload contains the task-only fields.
	for _, key := range required {
		if key == "title" {
			name = "AgentTask"
			fields = []string{"id", "session_id", "workspace_id", "ext_id", "title", "status", "position", "created_at", "updated_at", "source", "description", "nudge_pending", "nudged_at"}
			break
		}
	}
	schema := serdejson.Schema{Name: name}
	contains := func(list []string, key string) bool {
		for _, v := range list {
			if v == key {
				return true
			}
		}
		return false
	}
	for _, key := range fields {
		f := serdejson.Field{Name: key, Kind: serdejson.String, Required: contains(required, key), Nullable: !contains(nonNull, key)}
		switch key {
		case "detail":
			f.Kind = serdejson.Value
		case "position":
			f.Kind = serdejson.Int64
		case "nudge_pending":
			f.Kind = serdejson.Bool
			f.Default = true
		case "source":
			if name == "AgentTask" {
				f.Default = true
			} else {
				f.Kind = serdejson.Enum
				f.Variants = []string{"user", "agent", "otto"}
			}
		case "kind":
			f.Kind = serdejson.Enum
			f.Variants = []string{"session", "prompt", "skill", "command", "tool", "file", "web", "task", "note", "other"}
		case "level":
			f.Kind = serdejson.Enum
			f.Variants = []string{"info", "warn", "error"}
		case "status":
			f.Kind = serdejson.Enum
			f.Variants = []string{"pending", "in_progress", "completed", "blocked", "cancelled"}
		case "description", "nudged_at":
			f.Default = true
		}
		schema.Fields = append(schema.Fields, f)
	}
	values, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	data, e2 := json.Marshal(values)
	if e2 != nil {
		return e2
	}
	return json.Unmarshal(data, target)
}
