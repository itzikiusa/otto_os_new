package mcpstdio

import "testing"

func TestToolsUpsertCollectionIntentHasCanonicalSchema(t *testing.T) {
	spec, err := toolsGovernedSpec("otto_api_upsert_request")
	if err != nil {
		t.Fatal(err)
	}
	if spec == nil {
		t.Fatal("upsert has no canonical authority")
	}
	property := serverValue(serverValue(spec["inputSchema"], "properties"), "collection_name")
	if serverString(property, "type") != "string" {
		t.Fatal("approved collection intent missing from canonical accepted schema")
	}
}
