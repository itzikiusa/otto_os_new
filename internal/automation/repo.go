package automation

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
	"reflect"
	"strconv"
	"strings"
)

func withWrite(ctx context.Context, store *state.Store, begin, commit string, fn func(*sql.Tx) error) error {
	entered := false
	var failure error
	e := store.WithWrite(ctx, func(tx *sql.Tx) error { entered = true; failure = fn(tx); return failure })
	if failure != nil {
		return failure
	}
	if e == nil {
		return nil
	}
	if entered {
		return dbError(commit, e)
	}
	return dbError(begin, e)
}

func sourceJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

type scanner interface{ Scan(...any) error }
type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	var domain core.Error
	if errors.As(e, &domain) {
		return e
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func internal(message string) error { return core.Error{Kind: core.Internal, Detail: message} }
func valueWire(raw json.RawMessage) (string, error) {
	if raw == nil {
		return "null", nil
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return "", e
	}
	b, e := orderedjson.Marshal(v)
	return string(b), e
}
func fallbackValue(raw string) json.RawMessage {
	b, e := valueWire([]byte(raw))
	if e != nil {
		return json.RawMessage("null")
	}
	return json.RawMessage(b)
}
func equalJSON(a, b json.RawMessage) bool {
	if a == nil {
		a = json.RawMessage("null")
	}
	if b == nil {
		b = json.RawMessage("null")
	}
	x, e := orderedjson.Decode(a)
	if e != nil {
		return false
	}
	y, e := orderedjson.Decode(b)
	return e == nil && equalValue(x, y)
}
func equalValue(a, b any) bool {
	switch x := a.(type) {
	case *orderedjson.Object:
		y, ok := b.(*orderedjson.Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		same := true
		x.Range(func(k string, v any) bool {
			other, exists := y.Get(k)
			same = exists && equalValue(v, other)
			return same
		})
		return same
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i, v := range x {
			if !equalValue(v, y[i]) {
				return false
			}
		}
		return true
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		xf, yf := strings.ContainsAny(string(x), ".eE"), strings.ContainsAny(string(y), ".eE")
		if xf != yf {
			return false
		}
		if !xf {
			return x == y
		}
		xx, e := strconv.ParseFloat(string(x), 64)
		yy, f := strconv.ParseFloat(string(y), 64)
		return e == nil && f == nil && xx == yy
	default:
		return reflect.DeepEqual(a, b)
	}
}

// Typed source Schema is kept alongside the DTO: missing required fields,
// duplicate known fields, numeric kinds, Option/null and IgnoredAny all remain
// the shared serde visitor's responsibility (not encoding/json permissiveness).
func scheduledTaskSchema() serdejson.Schema {
	s := serdejson.Schema{Name: "ScheduledTask"}
	for _, name := range []string{"id", "workspace_id", "name", "kind", "prompt", "provider", "model", "cwd", "timezone", "sandbox", "created_at", "updated_at"} {
		s.Fields = append(s.Fields, serdejson.Field{Name: name, Kind: serdejson.String, Required: true})
	}
	for _, name := range []string{"skill", "workflow_id", "last_run_at", "last_status", "next_run_at", "armed_at", "created_by"} {
		s.Fields = append(s.Fields, serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true, Default: name == "armed_at"})
	}
	for _, name := range []string{"enabled", "notify_on_change", "attach_proof"} {
		s.Fields = append(s.Fields, serdejson.Field{Name: name, Kind: serdejson.Bool, Required: true})
	}
	s.Fields = append(s.Fields, serdejson.Field{Name: "max_retries", Kind: serdejson.Int64, Required: true}, serdejson.Field{Name: "schedule", Kind: serdejson.Value, Required: true}, serdejson.Field{Name: "destination", Kind: serdejson.Value, Required: true})
	return s
}
func decodeTyped(raw []byte, s serdejson.Schema, out any) error {
	fields, e := serdejson.Parse(raw, s)
	if e != nil {
		return errors.New(e.Plain())
	}
	wire, e2 := json.Marshal(fields)
	if e2 != nil {
		return e2
	}
	return json.Unmarshal(wire, out)
}
