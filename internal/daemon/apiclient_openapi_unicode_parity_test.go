package daemon

import (
	"encoding/json"
	"otto/internal/apiclient"
	"testing"
)

// Source rest.rs::operation_id uses Rust Unicode alphanumeric, including the
// alphabetic Devanagari vowel sign U+093E. Both operations must retain their
// original identity through the real save/store/public collection export path.
func TestAPIClientOpenAPIUnicodeAlphabeticPathIdentityAtActualApp(t *testing.T) {
	f, token, workspace := workbenchActualFixture(t)
	base := "/api/v1/workspaces/" + workspace + "/api-client/"
	created := call(t, f.app.handler, "POST", base+"collections", `{"name":"Unicode public export"}`, token, nil)
	status(t, created, 200)
	var collection apiclient.Collection
	if e := json.Unmarshal(created.Body.Bytes(), &collection); e != nil || collection.ID == "" {
		t.Fatal("actual collection fixture was not persisted", created.Body.String(), e)
	}
	cases := []struct{ name, path, operation string }{
		{"alphabetic vowel", "/क\u093e", "get_क\u093e"},
		{"literal punctuation", "/क-", "get_क_"},
	}
	for _, c := range cases {
		original := "https://fixture.invalid" + c.path
		body, e := json.Marshal(map[string]any{"collection_id": collection.ID, "name": c.name, "method": "GET", "url": original})
		if e != nil {
			t.Fatal(e)
		}
		stored := call(t, f.app.handler, "POST", base+"requests", string(body), token, nil)
		status(t, stored, 200)
		var request apiclient.Request
		if e = json.Unmarshal(stored.Body.Bytes(), &request); e != nil || request.ID == "" || request.URL != original {
			t.Fatal("fixture must preserve the source URL in actual saved state", stored.Body.String(), e)
		}
	}
	exported := call(t, f.app.handler, "GET", base+"collections/"+collection.ID+"/openapi", "", token, nil)
	status(t, exported, 200)
	var document struct {
		OpenAPI string `json:"openapi"`
		Paths   map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
	}
	if e := json.Unmarshal(exported.Body.Bytes(), &document); e != nil || document.OpenAPI != "3.0.3" || len(document.Paths) != 2 {
		t.Fatal("actual collection export lost persisted request paths", exported.Body.String(), e)
	}
	for _, c := range cases {
		if got := document.Paths[c.path]["get"].OperationID; got != c.operation {
			t.Errorf("public OpenAPI operation identity for %q = %q, original source requires %q", c.path, got, c.operation)
		}
	}
	if document.Paths[cases[0].path]["get"].OperationID == document.Paths[cases[1].path]["get"].OperationID {
		t.Error("the port collapsed two originally distinct operationIds")
	}
}
