package mcpstdio

import (
	"os"
	"reflect"
	"testing"

	"otto/internal/orderedjson"
)

func TestToolsCatalogNativeNamesAndSchemasAgainstOriginalSourceSnapshot(t *testing.T) {
	raw, err := os.ReadFile("testdata/tools-list-source-snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := orderedjson.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := value.(*orderedjson.Object)
	schemas := objectField(t, snapshot, "schemas:default")
	catalog, err := nativeCatalog()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	twins := 0
	assistant := 0
	for _, entry := range catalog {
		object, ok := entry.(*orderedjson.Object)
		if !ok {
			t.Fatalf("entry=%T", entry)
		}
		name := textField(t, object, "name")
		if seen[name] {
			t.Errorf("duplicate native name %s", name)
		}
		seen[name] = true
		if len(name) >= 10 && name[:10] == "assistant_" {
			assistant++
			continue
		}
		expected, present := schemas.Get(name)
		if !present {
			t.Errorf("source default schema missing native %s", name)
			continue
		}
		expected = reviewNativeExpectedSchema(t, name, expected)
		actual, _ := object.Get("inputSchema")
		if !reflect.DeepEqual(normalizedCatalogShape(t, actual), normalizedCatalogShape(t, expected)) {
			t.Errorf("source schema changed for %s", name)
		}
		if len(name) > 5 && name[:5] == "otto_" {
			twins++
		}
		if object.Len() != 3 {
			t.Errorf("native protocol spec %s has%d fields", name, object.Len())
		}
	}
	if len(catalog) != 111 || assistant != 8 || twins < 46 {
		t.Fatalf("catalog=%d assistant=%d Otto names=%d", len(catalog), assistant, twins)
	}
	catalog[0].(*orderedjson.Object).Set("name", "mutated fixture")
	again, err := nativeCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if textField(t, again[0].(*orderedjson.Object), "name") == "mutated fixture" {
		t.Fatal("catalog accessor leaked mutable shared state")
	}
}
func normalizedCatalogShape(t *testing.T, value any) any {
	t.Helper()
	raw, err := orderedjson.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	// Original fixture object key order is canonicalized by its source snapshot
	// collector; compare schema keys structurally while retaining all values.
	var convert func(any) any
	convert = func(v any) any {
		switch x := v.(type) {
		case *orderedjson.Object:
			m := map[string]any{}
			x.Range(func(k string, v any) bool { m[k] = convert(v); return true })
			return m
		case []any:
			a := make([]any, len(x))
			for i, v := range x {
				a[i] = convert(v)
			}
			return a
		default:
			return v
		}
	}
	decoded, err := orderedjson.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return convert(decoded)
}
