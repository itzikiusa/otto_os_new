package sessionmodel

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestSourceSessionEnumsAndForegroundSources(t *testing.T) {
	for _, value := range []string{"running", "working", "idle", "exited", "reconnectable"} {
		status, ok := ParseStatus(value)
		if !ok || string(status) != value {
			t.Fatal(value)
		}
		var decoded Status
		if err := json.Unmarshal([]byte(`"`+value+`"`), &decoded); err != nil || decoded != status {
			t.Fatalf("%s %v", value, err)
		}
	}
	if _, ok := ParseStatus("unknown"); ok {
		t.Fatal("invalid status")
	}
	for _, value := range []string{"agent", "connection"} {
		kind, ok := ParseKind(value)
		if !ok || string(kind) != value {
			t.Fatal(value)
		}
	}
	if _, ok := ParseKind("shell"); ok {
		t.Fatal("invalid kind")
	}
	want := []string{"channel", "review", "review_summarizer", "skilleval", "skillreview", "product-analysis", "product_refine", "swarm", "canvas_assist", "canvas_assist_preview", "mockup_assist", "db_assist", "workflow", "vault-docs", "vault-docs-review", "pr-draft", "commit-draft", "insights", "run_with_otto", "goal_loop", "discovery_chat", "scheduled_task", "finding", "assistant", "design_assist", "browser_summarize"}
	if !reflect.DeepEqual(BackgroundSources(), want) {
		t.Fatal(BackgroundSources())
	}
	copy := BackgroundSources()
	copy[0] = "modified"
	if !reflect.DeepEqual(BackgroundSources(), want) {
		t.Fatal("classification constants mutable")
	}
	for _, source := range want {
		meta, _ := json.Marshal(map[string]string{"source": source})
		if (Session{Kind: Agent, Meta: meta}).IsForegroundAgent() {
			t.Fatal(source)
		}
	}
	for _, meta := range []string{`{}`, `{"source":null}`, `{"source":7}`, `{"source":["review"]}`, `{"source":"Review"}`, `{"source":"manual"}`, `[]`, `null`} {
		if !(Session{Kind: Agent, Meta: json.RawMessage(meta)}).IsForegroundAgent() {
			t.Fatal(meta)
		}
		if (Session{Kind: Connection, Meta: json.RawMessage(meta)}).IsForegroundAgent() {
			t.Fatal("connection classified as agent")
		}
	}
}
