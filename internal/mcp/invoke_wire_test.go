package mcp

import (
	"context"
	"encoding/json"
	"otto/internal/settings"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceInvokeOutcomeWireOptionalValuesAndFloatKinds(t *testing.T) {
	for _, content := range []any{nil, map[string]any{"value": float64(1)}} {
		raw, err := json.Marshal(InvokeOutcome{Decision: "allowed", Executed: true, Content: content})
		if err != nil {
			t.Fatal(err)
		}
		var object map[string]json.RawMessage
		if err = json.Unmarshal(raw, &object); err != nil {
			t.Fatal(err)
		}
		if _, ok := object["content"]; !ok {
			t.Fatal("source Some(Value::Null) lost content field")
		}
		if string(object["is_error"]) != "false" {
			t.Fatal("executed source is_error:false omitted")
		}
		if content != nil && !strings.Contains(string(raw), `"value":1.0`) {
			t.Fatal("source float kind lost", string(raw))
		}
	}
	raw, err := json.Marshal(InvokeOutcome{Decision: "denied", Reason: pointer("no")})
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	json.Unmarshal(raw, &object)
	for _, key := range []string{"content", "is_error", "preview", "approval_id"} {
		if _, ok := object[key]; ok {
			t.Fatal("source absent optional field emitted", key)
		}
	}
}

func TestSourceDangerousSettingRequiresActualBoolean(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "setting.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service := &Service{options: ServiceOptions{Store: store}}
	for _, tc := range []struct {
		raw  string
		want bool
	}{{"true", true}, {"false", false}, {" null ", true}, {`"false"`, true}, {`{}`, true}} {
		if err = settings.New(store).Put(ctx, "mcp_require_approval_dangerous", json.RawMessage(tc.raw)); err != nil {
			t.Fatal(err)
		}
		// Existing imported rows may retain insignificant whitespace.
		if _, err = store.Writer.Exec(`UPDATE settings SET value_json=? WHERE key='mcp_require_approval_dangerous'`, tc.raw); err != nil {
			t.Fatal(err)
		}
		if got := service.requireDangerous(ctx); got != tc.want {
			t.Fatal(tc.raw, got, tc.want)
		}
	}
}
