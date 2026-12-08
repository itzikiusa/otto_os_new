// Package mcprepo implements source MCP persistence on the shared state store.
// Authorization, secret values and transport effects belong to the service.
package mcprepo

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	sqlite "github.com/mattn/go-sqlite3"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"otto/internal/serdejson"
)

func dbError(label string, err error) error {
	if err == nil {
		return nil
	}
	var domain core.Error
	if errors.As(err, &domain) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}
func uniqueError(label, conflict string, err error) error {
	var se sqlite.Error
	if errors.As(err, &se) && (se.ExtendedCode == sqlite.ErrConstraintUnique || se.ExtendedCode == sqlite.ErrConstraintPrimaryKey) {
		return core.Error{Kind: core.Conflict, Detail: conflict}
	}
	return dbError(label, err)
}
func now() string { return chronotime.Now().RFC3339() }
func encode(value any, fallback string) string {
	raw, err := valuejson.Marshal(value)
	if err != nil {
		return fallback
	}
	return string(raw)
}
func vector(value []string) string {
	if value == nil {
		value = []string{}
	}
	return encode(value, "[]")
}
func stringMap(value map[string]string) string {
	if value == nil {
		value = map[string]string{}
	}
	return encode(value, "{}")
}
func parseVector(raw string) []string {
	if _, err := serdejson.ParseValue([]byte(raw)); err != nil {
		return []string{}
	}
	var fields []json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil || fields == nil {
		return []string{}
	}
	result := make([]string, len(fields))
	for i, field := range fields {
		field = bytes.TrimSpace(field)
		// Go's string decoder accepts null as an empty string; source Vec<String>
		// rejects the whole collection and its mapper falls back to an empty Vec.
		if len(field) == 0 || field[0] != '"' || json.Unmarshal(field, &result[i]) != nil {
			return []string{}
		}
	}
	return result
}
func parseMap(raw string) map[string]string {
	result, err := serdejson.ParseStringMap([]byte(raw))
	if err != nil || result == nil {
		return map[string]string{}
	}
	return result
}
func parseJSON(raw string) (any, error) {
	value, err := valuejson.DecodeOrdered([]byte(raw))
	if err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
	}
	return value, nil
}

type scanner interface{ Scan(...any) error }

func optionalVector(value *[]string) any {
	if value == nil {
		return nil
	}
	return vector(*value)
}
func optionalMap(value *map[string]string) any {
	if value == nil {
		return nil
	}
	return stringMap(*value)
}
