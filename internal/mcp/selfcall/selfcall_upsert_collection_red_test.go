package selfcall

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/orderedjson"
)

// These exercise only approved executor work; daemon tests separately prove
// denied/pending invocations never enter this executor.
func TestApprovedUpsertCollectionIntentAndFailureOrder(t *testing.T) {
	for _, mode := range []string{"missing", "existing", "ambiguous", "collection-error", "request-error"} {
		t.Run(mode, func(t *testing.T) {
			var seen []string
			collections, requests := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, r.Method+" "+r.URL.Path)
				if r.Header.Get("Authorization") != "Bearer approved-fixture-token" {
					t.Error("lost approved self-call identity")
				}
				switch {
				case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/overview"):
					if mode == "existing" {
						io.WriteString(w, `{"collections":[{"id":"collection-fixture","name":"Team"}]}`)
					} else if mode == "ambiguous" {
						io.WriteString(w, `{"collections":[{"id":"a","name":"Team"},{"id":"b","name":"team"}]}`)
					} else {
						io.WriteString(w, `{"collections":[]}`)
					}
				case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/collections"):
					collections++
					if mode == "collection-error" {
						http.Error(w, "synthetic collection error", 500)
						return
					}
					io.WriteString(w, `{"id":"collection-fixture"}`)
				case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/requests"):
					requests++
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if body["collection_id"] != "collection-fixture" {
						t.Errorf("collection intent was not applied: %v", body)
					}
					if mode == "request-error" {
						http.Error(w, "synthetic request error", 500)
						return
					}
					io.WriteString(w, `{"id":"request-fixture"}`)
				case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/requests/request-fixture"):
					if r.URL.Query().Get("shape") != "agent" {
						t.Error("omitted masked verification read")
					}
					io.WriteString(w, `{"id":"request-fixture","auth":{"password":"[secret]"}}`)
				default:
					t.Errorf("unexpected executor request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			args, _ := orderedjson.Decode([]byte(`{"workspace_id":"workspace-fixture","name":"Request","method":"GET","url":"https://example.invalid","collection_name":"Team"}`))
			value, err := UpsertRequestPreserving(context.Background(), server.Client(), server.URL, "approved-fixture-token", args)
			switch mode {
			case "missing":
				if err != nil || collections != 1 || requests != 1 || len(seen) != 4 {
					t.Fatalf("missing intent: collections=%d requests=%d seen=%v err=%v value=%v", collections, requests, seen, err, value)
				}
			case "existing":
				if err != nil || collections != 0 || requests != 1 || len(seen) != 3 {
					t.Fatalf("existing collection duplicated: collections=%d requests=%d seen=%v err=%v", collections, requests, seen, err)
				}
			case "ambiguous":
				if err == nil || collections != 0 || requests != 0 || len(seen) != 1 {
					t.Fatalf("ambiguous name mutated: collections=%d requests=%d seen=%v err=%v", collections, requests, seen, err)
				}
			case "collection-error":
				if err == nil || collections != 1 || requests != 0 || len(seen) != 2 {
					t.Fatalf("collection failure proceeded: collections=%d requests=%d seen=%v err=%v", collections, requests, seen, err)
				}
			case "request-error":
				if err == nil || collections != 1 || requests != 1 || len(seen) != 3 {
					t.Fatalf("request failure masked/continued: collections=%d requests=%d seen=%v err=%v", collections, requests, seen, err)
				}
			}
		})
	}
}
