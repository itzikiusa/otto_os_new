package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestCanonicalSourceHashOrderingAndExactArgumentKinds(t *testing.T) {
	first := map[string]any{"z": []any{true, "text"}, "a": map[string]any{"x": 1}}
	second := map[string]any{"a": map[string]any{"x": 1}, "z": []any{true, "text"}}
	a, err := CanonicalHash(first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := CanonicalHash(second)
	if err != nil || a != b {
		t.Fatal("object ordering changed hash", err)
	}
	changed := map[string]any{"a": map[string]any{"x": 2}, "z": []any{true, "text"}}
	if c, err := CanonicalHash(changed); err != nil || c == a {
		t.Fatal("argument swap not bound", err)
	}
	// Source Debug object key uses \\0, scalar serde string uses \\u0000.
	value := map[string]any{"nul\x00": "scalar\x00"}
	want := sha256.Sum256([]byte(`{"nul\0":"scalar\u0000"}`))
	if got, err := CanonicalHash(value); err != nil || got != hex.EncodeToString(want[:]) {
		t.Fatal("source Debug/JSON distinction lost", got, err)
	}
	integer, err := CanonicalHash(map[string]any{"n": json.Number("1")})
	if err != nil {
		t.Fatal(err)
	}
	floating, err := CanonicalHash(map[string]any{"n": json.Number("1.0")})
	if err != nil || integer == floating {
		t.Fatal("source number kind lost", err)
	}
}

func TestCanonicalTypedValueDoesNotAddJSONDecodeDepthLimit(t *testing.T) {
	var value any = "leaf"
	for range 200 {
		value = map[string]any{"node": value}
	}
	if _, err := CanonicalHash(value); err != nil {
		t.Fatalf("typed source Value hash introduced deserializer depth cap: %v", err)
	}
}
