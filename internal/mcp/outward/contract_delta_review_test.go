package outward

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"otto/internal/orderedjson"
	"reflect"
	"testing"
)

// Immutable Rust source evidence plus the independently reviewed two-row API
// contract extension. Never generate expected values by calling ToolSpecs.
const reviewCatalogDeltaJSON = "[{\"name\":\"otto.api_history\",\"before\":{\"name\":\"otto.api_history\",\"mutating\":false,\"category\":\"API Client\",\"description\":\"READ-ONLY: search past API executions, or pass `id` for one history entry and its response. Stored auth and sensitive response values are masked.\",\"inputSchema\":{\"type\":\"object\",\"required\":[\"workspace_id\"],\"properties\":{\"workspace_id\":{\"type\":\"string\"},\"id\":{\"type\":\"string\"},\"limit\":{\"type\":\"integer\"},\"q\":{\"type\":\"string\"},\"status\":{\"type\":\"integer\"},\"request_id\":{\"type\":\"string\"},\"source\":{\"type\":\"string\",\"enum\":[\"agent\",\"human\"]}}}},\"after\":{\"name\":\"otto.api_history\",\"mutating\":false,\"category\":\"API Client\",\"description\":\"READ-ONLY: search past API executions, or pass `id` for one history entry and its response. Stored auth and sensitive response values are masked.\",\"inputSchema\":{\"type\":\"object\",\"required\":[\"workspace_id\"],\"properties\":{\"workspace_id\":{\"type\":\"string\"},\"id\":{\"type\":\"string\"},\"limit\":{\"type\":\"integer\"},\"q\":{\"type\":\"string\"},\"status\":{\"type\":\"integer\"},\"request_id\":{\"type\":\"string\"},\"source\":{\"type\":\"string\",\"enum\":[\"agent\",\"human\"]},\"summary\":{\"type\":\"boolean\",\"description\":\"Return lightweight history summaries when true. Native session history defaults to summaries.\"}}}}},{\"name\":\"otto.api_upsert_request\",\"before\":{\"name\":\"otto.api_upsert_request\",\"mutating\":true,\"category\":\"API Client\",\"description\":\"Create or update a saved API request. Pass `request_id` (id or name) to update; `name`, `method`, and `url` are required for both. On update every omitted field (headers, query, body_mode, body, collection_id, auth, extras) KEEPS its stored value — only what you pass changes. Returns the saved request in the masked agent shape. DANGEROUS: persists a saved request — approval-gated.\",\"inputSchema\":{\"type\":\"object\",\"required\":[\"workspace_id\",\"name\",\"method\",\"url\"],\"properties\":{\"workspace_id\":{\"type\":\"string\"},\"request_id\":{\"type\":\"string\",\"description\":\"Saved request id or name (otto.api_list), within `workspace_id`.\"},\"collection_id\":{\"type\":[\"string\",\"null\"]},\"name\":{\"type\":\"string\"},\"method\":{\"type\":\"string\"},\"url\":{\"type\":\"string\"},\"headers\":{\"type\":\"array\"},\"query\":{\"type\":\"array\"},\"body_mode\":{\"type\":\"string\"},\"body\":{\"type\":\"string\"},\"auth\":{\"type\":\"object\"},\"extras\":{\"type\":\"object\"}}}},\"after\":{\"name\":\"otto.api_upsert_request\",\"mutating\":true,\"category\":\"API Client\",\"description\":\"Create or update a saved API request; request_id (id or name) updates and preserves omitted fields. Create with name and url (method defaults GET), or name and curl. curl supplies parsed request fields; explicit fields override them. collection_name reuses a unique matching collection or creates it after approval unless collection_id is explicit. docs_md updates extras documentation. Returns the masked agent shape. DANGEROUS: persists a saved request and optionally a collection — approval-gated.\",\"inputSchema\":{\"type\":\"object\",\"required\":[\"workspace_id\"],\"properties\":{\"workspace_id\":{\"type\":\"string\"},\"request_id\":{\"type\":\"string\",\"description\":\"Saved request id or name (otto.api_list), within `workspace_id`.\"},\"collection_id\":{\"type\":[\"string\",\"null\"]},\"name\":{\"type\":\"string\"},\"method\":{\"type\":\"string\",\"default\":\"GET\"},\"url\":{\"type\":\"string\"},\"headers\":{\"type\":\"array\"},\"query\":{\"type\":\"array\"},\"body_mode\":{\"type\":\"string\"},\"body\":{\"type\":\"string\"},\"auth\":{\"type\":\"object\"},\"extras\":{\"type\":\"object\"},\"curl\":{\"type\":\"string\",\"description\":\"cURL command parsed as data before approval hashing; never executed as a shell command.\"},\"collection_name\":{\"type\":\"string\",\"description\":\"Unique collection name; reused or created only inside approved execution. Explicit collection_id takes precedence.\"},\"docs_md\":{\"type\":\"string\",\"description\":\"Request documentation; merges into extras while retaining omitted stored extras.\"},\"ssh_connection_id\":{\"type\":[\"string\",\"null\"]}},\"anyOf\":[{\"required\":[\"request_id\"]},{\"required\":[\"name\",\"url\"]},{\"required\":[\"name\",\"curl\"]}]}}}]"

func reviewActiveCatalogExpected(t *testing.T, baseline []byte) []any {
	t.Helper()
	sum := sha256.Sum256(baseline)
	if hex.EncodeToString(sum[:]) != "8cd3fc15f305d5acd9f67386f223ad8d997059d4aef67a7224fd2f4aab355d37" {
		t.Fatal("immutable source catalog evidence changed")
	}
	decoded, err := orderedjson.Decode(baseline)
	if err != nil {
		t.Fatal(err)
	}
	rows := decoded.([]any)
	changes, err := orderedjson.Decode([]byte(reviewCatalogDeltaJSON))
	if err != nil {
		t.Fatal(err)
	}
	changed := map[string]bool{}
	for _, value := range changes.([]any) {
		change := value.(*orderedjson.Object)
		name, _ := change.Get("name")
		before, _ := change.Get("before")
		after, _ := change.Get("after")
		if name != "otto.api_history" && name != "otto.api_upsert_request" {
			t.Fatal("unapproved contract delta", name)
		}
		beforeObject := before.(*orderedjson.Object)
		afterObject := after.(*orderedjson.Object)
		for _, key := range []string{"name", "category", "mutating"} {
			a, _ := beforeObject.Get(key)
			b, _ := afterObject.Get(key)
			if !reflect.DeepEqual(a, b) {
				t.Fatal("API delta altered identity or authority tier", name, key)
			}
		}
		found := false
		for i, row := range rows {
			object := row.(*orderedjson.Object)
			actualName, _ := object.Get("name")
			if actualName == name {
				if !reflect.DeepEqual(row, before) {
					t.Fatal("delta baseline differs from immutable source", name)
				}
				rows[i] = orderedjson.Clone(after)
				found = true
				changed[name.(string)] = true
				break
			}
		}
		if !found {
			t.Fatal("contract delta names missing source tool", name)
		}
	}
	if len(rows) != 233 || len(changed) != 2 {
		t.Fatalf("contract delta scope rows=%d changed=%v", len(rows), changed)
	}
	return rows
}
func TestReviewedCatalogDeltaKeepsImmutableSourceEvidence(t *testing.T) {
	raw, err := os.ReadFile("testdata/catalog-source.json")
	if err != nil {
		t.Fatal(err)
	}
	_ = reviewActiveCatalogExpected(t, raw)
}
