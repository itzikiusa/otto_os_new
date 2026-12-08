package connectionshttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/httpjson"
)

func httpjsonOptional(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	return httpjson.OptionalDecode(w, r, openSchema)
}
func stringField(m map[string]json.RawMessage, k string) *string { return httpjson.StringField(m, k) }
func decodeUnsaved(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	return httpjson.Decode(w, r, unsavedSchema)
}
