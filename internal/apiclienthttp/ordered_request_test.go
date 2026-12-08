package apiclienthttp

import (
	"context"
	"encoding/json"
	"testing"
)

// Source ApiRequest fields are preserve_order Values. This is actual fresh
// HTTP decoding→secret handling→SQLite persistence, not a raw-input capture.
func TestRequestHTTPPersistsSourceNestedValueOrder(t *testing.T) {
	h := setupHTTP(t).(*handler)
	base := "/api/v1/workspaces/w1/api-client/requests"
	headers := `[{"enabled":true,"value":"before","key":"X-Ordered","nested":{"z":1,"a":2}}]`
	query := `[{"value":"query","key":"q","enabled":true,"nested":{"z":1,"a":2}}]`
	auth := `{"z":1,"type":"none","a":{"z":2,"a":3}}`
	result := call(h, "POST", base, "root", `{"name":"Ordered","method":"GET","url":"http://not-contacted.invalid","headers":`+headers+`,"query":`+query+`,"auth":`+auth+`}`)
	if result.Code != 200 {
		t.Fatal(result.Code, result.Body.String())
	}
	id := bodyObject(t, result)["id"].(string)
	var actualHeaders, actualQuery, actualAuth string
	if err := h.o.Store.Reader.QueryRowContext(context.Background(), `SELECT headers_json,query_json,auth_json FROM api_requests WHERE id=?`, id).Scan(&actualHeaders, &actualQuery, &actualAuth); err != nil {
		t.Fatal(err)
	}
	if actualHeaders != headers {
		t.Error("source persisted Headers Value order lost", actualHeaders)
	}
	if actualQuery != query {
		t.Error("source persisted Query Value order lost", actualQuery)
	}
	if actualAuth != auth {
		t.Error("source persisted Auth Value order lost", actualAuth)
	}
}

func TestRequestHTTPGetPatchAndOmittedAuthRetainCurrentValueOrder(t *testing.T) {
	h := setupHTTP(t).(*handler)
	base := "/api/v1/workspaces/w1/api-client/requests"
	headers := `[{"value":"before","key":"X","nested":{"z":1,"a":2}}]`
	auth := `{"z":1,"type":"none","a":{"z":2,"a":3}}`
	created := call(h, "POST", base, "root", `{"name":"Source","method":"GET","url":"http://not-contacted.invalid","headers":`+headers+`,"auth":`+auth+`}`)
	if created.Code != 200 {
		t.Fatal(created.Code, created.Body.String())
	}
	id := bodyObject(t, created)["id"].(string)
	get := call(h, "GET", base+"/"+id, "root", "")
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(get.Body.Bytes(), &fields); err != nil || get.Code != 200 {
		t.Fatal(get.Code, get.Body.String(), err)
	}
	if string(fields["headers"]) != headers || string(fields["auth"]) != auth {
		t.Fatal("GET lost source Value order", get.Body.String())
	}
	updated := `[{"nested":{"b":2,"a":1},"key":"X","value":"changed"}]`
	patched := call(h, "PATCH", base+"/"+id, "root", `{"name":"Updated","method":"GET","url":"http://not-contacted.invalid","headers":`+updated+`}`)
	if patched.Code != 200 {
		t.Fatal(patched.Code, patched.Body.String())
	}
	fields = nil
	if err := json.Unmarshal(patched.Body.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["headers"]) != updated || string(fields["auth"]) != auth {
		t.Fatal("PATCH/omitted Auth lost original or current Value order", patched.Body.String())
	}
	var storedHeaders, storedAuth string
	if err := h.o.Store.Reader.QueryRowContext(context.Background(), `SELECT headers_json,auth_json FROM api_requests WHERE id=?`, id).Scan(&storedHeaders, &storedAuth); err != nil {
		t.Fatal(err)
	}
	if storedHeaders != updated || storedAuth != auth {
		t.Fatal("persisted PATCH differs from current/retained source Values", storedHeaders, storedAuth)
	}
}
