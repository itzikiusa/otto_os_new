package improve

import (
	"bytes"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"testing"
)

func TestSourceWriteConfigPreservesOtherKeys(t *testing.T) {
	t.Parallel()
	cfg := DefaultConfig()
	cfg.Enabled = true
	raw, e := WriteConfig(json.RawMessage(`{"keep":"me"}`), cfg)
	if e != nil {
		t.Fatal(e)
	}
	value, e := orderedjson.Decode(raw)
	if e != nil {
		t.Fatal(e)
	}
	root := value.(*orderedjson.Object)
	keep, _ := root.Get("keep")
	block, _ := root.Get("self_improvement")
	enabled, _ := block.(*orderedjson.Object).Get("enabled")
	if keep != "me" || enabled != true {
		t.Fatal(string(raw))
	}
}
func TestWriteConfigRetainsMaterializedOrderNullsAndChronoFormat(t *testing.T) {
	t.Parallel()
	cfg := DefaultConfig()
	at, e := chronotime.ParseRFC3339("2026-10-24T12:00:60.1Z")
	if e != nil {
		t.Fatal(e)
	}
	cfg.LastRunAt = &at
	raw, e := WriteConfig(json.RawMessage(`{"z":1,"self_improvement":{"old":true},"a":{"wide":18446744073709551615}}`), cfg)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.HasPrefix(raw, []byte(`{"z":1,"self_improvement":`)) || !bytes.Contains(raw, []byte(`"last_run_at":"2026-10-24T12:00:60.100Z"`)) || !bytes.Contains(raw, []byte(`"next_run_at":null`)) || !bytes.Contains(raw, []byte(`"wide":18446744073709551615`)) {
		t.Fatal(string(raw))
	}
	for _, root := range []string{`null`, `[]`, `42`, `"x"`} {
		out, e := WriteConfig(json.RawMessage(root), cfg)
		if e != nil || !bytes.HasPrefix(out, []byte(`{"self_improvement":`)) {
			t.Fatalf("%s %s %v", root, out, e)
		}
	}
}
