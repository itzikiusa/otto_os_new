package outward

import (
	"bytes"
	"os"
	"otto/internal/mcp/profiles"
	"otto/internal/orderedjson"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSourceCatalogExactEmittedValuesAndProfileCoverage(t *testing.T) {
	raw, err := os.ReadFile("testdata/catalog-source.json")
	if err != nil {
		t.Fatal(err)
	}
	source := reviewActiveCatalogExpected(t, raw)
	expected := make([]map[string]any, 0, len(source))
	for _, row := range source {
		object := row.(*orderedjson.Object)
		spec := map[string]any{}
		object.Range(func(key string, value any) bool { spec[key] = value; return true })
		expected = append(expected, spec)
	}
	got := ToolSpecs()
	if !reflect.DeepEqual(got, expected) {
		t.Fatal("catalog differs from immutable Rust source plus approved two-row API contract delta")
	}
	names := map[string]bool{}
	for _, spec := range got {
		name := spec["name"].(string)
		if names[name] {
			t.Fatal("duplicate", name)
		}
		names[name] = true
		bare := strings.TrimPrefix(name, "otto.")
		if ToolIsMutating(bare) != spec["mutating"].(bool) {
			t.Fatal("mutability mismatch", name)
		}
		matches := 0
		for _, group := range profiles.Groups() {
			if group.Contains(profiles.Canonical(name)) {
				matches++
			}
		}
		if matches != 1 {
			t.Fatal("tool must belong to exactly one source profile group", name, matches)
		}
		category := ToolCategory(bare)
		if category == nil || *category != spec["category"] {
			t.Fatal("category mismatch", name)
		}
	}
	// A caller editing a listed spec cannot mutate the cached authority used by
	// later enable/approval/category decisions.
	got[0]["name"] = "otto.changed"
	if ToolSpecs()[0]["name"] != expected[0]["name"] {
		t.Fatal("catalog data escaped mutable")
	}
}
func TestSourceCatalogEnableAndApprovalPolicy(t *testing.T) {
	if got := MergeEnabled(nil, []string{"ui_old"}, []string{"ui_old", "ui_new"}); !slices.Contains(got, "get_context_packet") || !slices.Contains(got, "ui_new") {
		t.Fatal(got)
	}
	empty := []string{}
	if got := MergeEnabled(&empty, []string{"ui_old"}, []string{"ui_old", "ui_new"}); !reflect.DeepEqual(got, []string{"ui_new"}) {
		t.Fatal(got)
	}
	saved := []string{"get_context_packet", "ui_new"}
	if got := MergeEnabled(&saved, nil, []string{"ui_new"}); !reflect.DeepEqual(got, saved) {
		t.Fatal(got)
	}
	for _, internal := range []bool{false, true} {
		for _, ui := range []bool{false, true} {
			for _, on := range []bool{false, true} {
				for _, enabled := range []bool{false, true} {
					list := []string{}
					if enabled {
						list = append(list, "x")
					}
					want := internal || ((on || ui) && enabled)
					if MCPToolEnabledForToken(internal, ui, on, list, "x") != want {
						t.Fatal(internal, ui, on, enabled)
					}
				}
			}
		}
	}
	for _, danger := range []bool{false, true} {
		for _, exempt := range []bool{false, true} {
			for _, grant := range []bool{false, true} {
				if ApprovalGated(danger, exempt, grant) != (danger && !exempt && !grant) {
					t.Fatal(danger, exempt, grant)
				}
			}
		}
	}
	normalized, err := NormalizeExemptTools([]string{" otto.create_pr ", "create_pr", "merge_pr"})
	if err != nil || !reflect.DeepEqual(normalized, []string{"create_pr", "merge_pr"}) {
		t.Fatal(normalized, err)
	}
	for input, message := range map[string]string{"get_context_packet": "not a mutating tool", "unknown": "unknown otto tool"} {
		if _, err := NormalizeExemptTools([]string{input}); err == nil || !strings.Contains(err.Error(), message) {
			t.Fatal(input, err)
		}
	}
	if got := PruneExemptTools([]string{"create_pr", "merge_pr", "create_pr"}, []string{"create_pr"}); !reflect.DeepEqual(got, []string{"create_pr", "create_pr"}) {
		t.Fatal(got)
	}
	if !ToolIsPersonOnly("approve_improvement_edit") || ToolIsPersonOnly("create_pr") || !ToolIsIrreversible("query_db") || ToolIsIrreversible("vault_delete") {
		t.Fatal("source dangerous tiers changed")
	}
	if !NativeSessionWriter("api_execute") || NativeSessionWriter("create_pr") {
		t.Fatal("source native session writer set changed")
	}
}

// Compare serialized schema bytes with immutable source plus the two explicit API deltas;
// decoding both sides via encoding/json float64 used to hide kind/order loss.
func TestSourceCatalogWireSchemaRetainsKindsAndOrder(t *testing.T) {
	raw, err := os.ReadFile("testdata/catalog-source.json")
	if err != nil {
		t.Fatal(err)
	}
	source := reviewActiveCatalogExpected(t, raw)
	got := ToolSpecs()
	for i, row := range source {
		schema, _ := row.(*orderedjson.Object).Get("inputSchema")
		want, err := orderedjson.Marshal(schema)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := orderedjson.Marshal(got[i]["inputSchema"])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(wire, want) {
			t.Fatalf("%s serialized schema loses source number kinds or field order", got[i]["name"])
		}
	}
}
