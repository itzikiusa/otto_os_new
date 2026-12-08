// Package httpjson adapts source Axum/Serde JSON extraction. Fields are ordered,
// case-sensitive and duplicate-sensitive; unknown fields use IgnoredAny rules.
package httpjson

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

type Kind = serdejson.Kind
type Field = serdejson.Field
type Schema = serdejson.Schema

const (
	String = serdejson.String
	Bool   = serdejson.Bool
	Value  = serdejson.Value
	Enum   = serdejson.Enum
	Struct = serdejson.Struct
	Array  = serdejson.Array
	Int64  = serdejson.Int64
)
const DefaultBodyLimit = 2 * 1024 * 1024

type Rejection struct {
	Status  int
	Message string
}

func (e *Rejection) Error() string { return e.Message }
func Text(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(message)))
	w.WriteHeader(status)
	_, _ = io.WriteString(w, message)
}
func jsonMedia(r *http.Request) bool {
	m, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return e == nil && (m == "application/json" || strings.HasPrefix(m, "application/") && strings.HasSuffix(m, "+json"))
}
func OptionalDecode(w http.ResponseWriter, r *http.Request, s Schema) (map[string]json.RawMessage, bool) {
	if !jsonMedia(r) {
		return nil, true
	}
	return Decode(w, r, s)
}
func Decode(w http.ResponseWriter, r *http.Request, s Schema) (map[string]json.RawMessage, bool) {
	return DecodeLimit(w, r, s, DefaultBodyLimit)
}

func StringField(v map[string]json.RawMessage, key string) *string {
	raw, ok := v[key]
	if !ok || string(raw) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil
	}
	return &s
}
func BoolField(v map[string]json.RawMessage, key string) *bool {
	raw, ok := v[key]
	if !ok || string(raw) == "null" {
		return nil
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return nil
	}
	return &b
}

func Parse(raw []byte, s Schema) (map[string]json.RawMessage, *Rejection) {
	value, e := serdejson.Parse(raw, s)
	if e == nil {
		return value, nil
	}
	return nil, rejectionFor(e)
}

func rejectionFor(e *serdejson.Error) *Rejection {
	status := 400
	prefix := "Failed to parse the request body as JSON: "
	if e.Category == serdejson.Data {
		status = 422
		prefix = "Failed to deserialize the JSON body into the target type: "
	}
	return &Rejection{status, prefix + e.Error()}
}
