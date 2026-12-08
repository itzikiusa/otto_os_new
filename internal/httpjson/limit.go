package httpjson

import (
	"encoding/json"
	"io"
	"net/http"
)

// DecodeLimit preserves the shared extractor with the caller's route-local
// Axum DefaultBodyLimit override. Decode retains the global two-MiB default.
func DecodeLimit(w http.ResponseWriter, r *http.Request, s Schema, limit int64) (map[string]json.RawMessage, bool) {
	raw, ok := readJSONBody(w, r, limit)
	if !ok {
		return nil, false
	}
	out, rejection := Parse(raw, s)
	if rejection != nil {
		Text(w, rejection.Status, rejection.Message)
		return nil, false
	}
	return out, true
}

// readJSONBody is shared by struct and root-field extraction. In particular,
// media rejection never reads/closes the caller body; limits read limit+1.
func readJSONBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	if !jsonMedia(r) {
		Text(w, 415, "Expected request with `Content-Type: application/json`")
		return nil, false
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if e != nil {
		Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return nil, false
	}
	if int64(len(raw)) > limit {
		Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return nil, false
	}
	return raw, true
}
