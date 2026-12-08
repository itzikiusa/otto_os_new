package mcpstdio

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"otto/internal/orderedjson"
	"reflect"
	"testing"
)

const reviewNativeSchemaDeltaJSON = "[{\"name\":\"otto_api_history\",\"before\":{\"type\":\"object\",\"properties\":{\"source\":{\"type\":\"string\",\"enum\":[\"agent\",\"human\"]},\"id\":{\"type\":\"string\"},\"limit\":{\"type\":\"integer\"},\"q\":{\"type\":\"string\"},\"status\":{\"type\":\"integer\"},\"request_id\":{\"type\":\"string\"}}},\"after\":{\"type\":\"object\",\"properties\":{\"id\":{\"type\":\"string\"},\"limit\":{\"type\":\"integer\"},\"q\":{\"type\":\"string\"},\"status\":{\"type\":\"integer\"},\"request_id\":{\"type\":\"string\"},\"source\":{\"type\":\"string\",\"enum\":[\"agent\",\"human\"]},\"summary\":{\"type\":\"boolean\",\"description\":\"Return lightweight history summaries when true. Native session history defaults to summaries.\"}}}},{\"name\":\"otto_api_upsert_request\",\"before\":{\"type\":\"object\",\"required\":[\"name\",\"method\",\"url\"],\"properties\":{\"extras\":{\"type\":\"object\"},\"request_id\":{\"type\":\"string\",\"description\":\"Saved request id or name (otto_api_list), within `workspace_id`.\"},\"collection_id\":{\"type\":[\"string\",\"null\"]},\"name\":{\"type\":\"string\"},\"method\":{\"type\":\"string\"},\"url\":{\"type\":\"string\"},\"headers\":{\"type\":\"array\"},\"query\":{\"type\":\"array\"},\"body_mode\":{\"type\":\"string\"},\"body\":{\"type\":\"string\"},\"auth\":{\"type\":\"object\"}}},\"after\":{\"type\":\"object\",\"properties\":{\"request_id\":{\"type\":\"string\",\"description\":\"Saved request id or name (otto_api_list), within `workspace_id`.\"},\"collection_id\":{\"type\":[\"string\",\"null\"]},\"name\":{\"type\":\"string\"},\"method\":{\"type\":\"string\",\"default\":\"GET\"},\"url\":{\"type\":\"string\"},\"headers\":{\"type\":\"array\"},\"query\":{\"type\":\"array\"},\"body_mode\":{\"type\":\"string\"},\"body\":{\"type\":\"string\"},\"auth\":{\"type\":\"object\"},\"extras\":{\"type\":\"object\"},\"curl\":{\"type\":\"string\",\"description\":\"cURL command parsed as data before approval hashing; never executed as a shell command.\"},\"collection_name\":{\"type\":\"string\",\"description\":\"Unique collection name; reused or created only inside approved execution. Explicit collection_id takes precedence.\"},\"docs_md\":{\"type\":\"string\",\"description\":\"Request documentation; merges into extras while retaining omitted stored extras.\"},\"ssh_connection_id\":{\"type\":[\"string\",\"null\"]}},\"anyOf\":[{\"required\":[\"request_id\"]},{\"required\":[\"name\",\"url\"]},{\"required\":[\"name\",\"curl\"]}]}}]"

func reviewNativeExpectedSchema(t *testing.T, name string, original any) any {
	t.Helper()
	if name != "otto_api_history" && name != "otto_api_upsert_request" {
		return original
	}
	raw, err := os.ReadFile("testdata/tools-list-source-snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != "1c42c8f3c0cb45c60c1ff7387a0a65c4efe81632100ab3c35cc923f520f49388" {
		t.Fatal("immutable native source snapshot changed")
	}
	values, err := orderedjson.Decode([]byte(reviewNativeSchemaDeltaJSON))
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range values.([]any) {
		entry := value.(*orderedjson.Object)
		candidate, _ := entry.Get("name")
		if candidate == name {
			before, _ := entry.Get("before")
			after, _ := entry.Get("after")
			if !reflect.DeepEqual(normalizedCatalogShape(t, original), normalizedCatalogShape(t, before)) {
				t.Fatal("native contract delta baseline differs", name)
			}
			return orderedjson.Clone(after)
		}
	}
	t.Fatal("missing approved native contract delta", name)
	return nil
}
