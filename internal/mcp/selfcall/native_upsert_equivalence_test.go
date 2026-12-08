package selfcall

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

// Exercises the real approved executor and pure normalization. It deliberately
// does not simulate policy success: the independent frozen daemon tests prove
// this executor is unreachable before authorization and approval.
func TestApprovedUpsertRetainsNativeUpdateSemantics(t *testing.T) {
	for _, tc := range []struct{ name, intent, want string }{
		{"omitted_stored_fields", `{"workspace_id":"ws","request_id":"r","name":"Renamed","url":"/explicit","collection_name":"New","docs_md":"Docs"}`,
			`{"name":"Renamed","method":"POST","url":"/explicit","headers":[{"key":"X-Stored","value":"keep","enabled":true}],"body_mode":"json","body":"stored","collection_id":"c","extras":{"v":1,"scripts":{"pre":"x()"},"docs_md":"Docs"}}`},
		{"curl_and_explicit_precedence", `{"workspace_id":"ws","request_id":"r","name":"Renamed","curl":"curl -X PUT -H 'Content-Type: application/json' --data 'curl-body' /curl","url":"/explicit","headers":[],"body":"explicit-body","collection_name":"New","docs_md":"Docs"}`,
			`{"name":"Renamed","method":"PUT","url":"/explicit","headers":[],"query":[],"body_mode":"json","body":"explicit-body","auth":{"type":"none"},"collection_id":"c","extras":{"v":1,"scripts":{"pre":"x()"},"docs_md":"Docs"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			collections, patches := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, r.Method+" "+r.URL.RequestURI())
				if r.Header.Get("Authorization") != "Bearer approved-native-fixture" {
					t.Error("approved caller identity lost")
				}
				raw, _ := io.ReadAll(r.Body)
				switch len(seen) {
				case 1:
					if r.Method != "GET" || r.URL.Path != "/api/v1/workspaces/ws/api-client/requests/r" {
						t.Error("stored read target/order changed", r.Method, r.URL)
					}
					io.WriteString(w, `{"name":"Old","method":"POST","url":"/old","headers":[{"key":"X-Stored","value":"keep","enabled":true}],"body_mode":"json","body":"stored","auth":{"token":"synthetic-never-echo"},"extras":{"v":1,"scripts":{"pre":"x()"}}}`)
				case 2:
					if r.Method != "GET" || r.URL.RequestURI() != "/api/v1/workspaces/ws/api-client/overview?kind=requests&q=New" {
						t.Error("collection resolution target/order changed", r.Method, r.URL)
					}
					io.WriteString(w, `{"collections":[]}`)
				case 3:
					collections++
					if r.Method != "POST" || r.URL.Path != "/api/v1/workspaces/ws/api-client/collections" || string(raw) != `{"name":"New"}` {
						t.Error("collection create differs", r.Method, r.URL, string(raw))
					}
					io.WriteString(w, `{"id":"c"}`)
				case 4:
					patches++
					if r.Method != "PATCH" || r.URL.Path != "/api/v1/workspaces/ws/api-client/requests/r" {
						t.Error("request update target differs", r.Method, r.URL)
					}
					actual, err := orderedjson.Decode(raw)
					if err != nil {
						t.Error(err)
						http.Error(w, "invalid save payload", 500)
						return
					}
					want, err := orderedjson.Decode([]byte(tc.want))
					if err != nil {
						t.Error(err)
						http.Error(w, "invalid expected payload", 500)
						return
					}
					if !reflect.DeepEqual(approvedUpsertShape(actual), approvedUpsertShape(want)) {
						t.Errorf("retained stored/curl/explicit/docs payload differs: actual=%s want=%s", raw, tc.want)
					}
					if strings.Contains(string(raw), "synthetic-never-echo") {
						t.Error("stored auth secret copied into save arguments")
					}
					io.WriteString(w, `{"id":"saved","auth":{"token":"never-echo"}}`)
				case 5:
					if r.Method != "GET" || r.URL.RequestURI() != "/api/v1/workspaces/ws/api-client/requests/saved?shape=agent" {
						t.Error("masked verification target/order differs", r.Method, r.URL)
					}
					io.WriteString(w, `{"id":"saved","name":"Renamed"}`)
				default:
					t.Error("unexpected extra native upsert step", r.Method, r.URL)
					http.Error(w, "extra", 500)
				}
			}))
			defer server.Close()
			intent, err := orderedjson.Decode([]byte(tc.intent))
			if err != nil {
				t.Fatal(err)
			}
			normalized, err := outward.NormalizeAPIUpsertIntent(intent)
			if err != nil {
				t.Fatal(err)
			}
			value, err := UpsertRequestPreserving(context.Background(), server.Client(), server.URL, "approved-native-fixture", normalized)
			if err != nil || len(seen) != 5 || collections != 1 || patches != 1 {
				t.Fatalf("approved native steps=%v collections=%d patches=%d err=%v", seen, collections, patches, err)
			}
			raw, _ := orderedjson.Marshal(value)
			if string(raw) != `{"id":"saved","name":"Renamed"}` {
				t.Fatalf("raw stored/saved payload echoed or masked result lost: %s", raw)
			}
		})
	}
}
func approvedUpsertShape(value any) any {
	switch item := value.(type) {
	case *orderedjson.Object:
		out := map[string]any{}
		item.Range(func(key string, value any) bool { out[key] = approvedUpsertShape(value); return true })
		return out
	case []any:
		out := make([]any, len(item))
		for i, value := range item {
			out[i] = approvedUpsertShape(value)
		}
		return out
	default:
		return value
	}
}
