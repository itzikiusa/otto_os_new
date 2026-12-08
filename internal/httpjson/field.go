package httpjson

import (
	"encoding/json"
	"net/http"
	"otto/internal/serdejson"
)

// DecodeField adapts the same source JSON extraction to a root Vec, map,
// scalar, or trusted custom typed visitor. Struct Decode's API stays unchanged.
func DecodeField(w http.ResponseWriter, r *http.Request, field Field) (json.RawMessage, bool) {
	raw, ok := readJSONBody(w, r, DefaultBodyLimit)
	if !ok {
		return nil, false
	}
	value, rejection := ParseField(raw, field)
	if rejection != nil {
		Text(w, rejection.Status, rejection.Message)
		return nil, false
	}
	return value, true
}
func ParseField(raw []byte, field Field) (json.RawMessage, *Rejection) {
	value, e := serdejson.ParseField(raw, field)
	if e != nil {
		return nil, rejectionFor(e)
	}
	return value, nil
}
