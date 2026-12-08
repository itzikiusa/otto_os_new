package adoptionqualify

import (
	"context"
	"testing"
)

func TestAuthorityExportsRealSourceSelectionProducerBindings(t *testing.T) {
	f := fixture(t)
	snapshot := verify(t, f)
	raw, err := snapshot.Authority(context.Background(), NativeSelection{Windows: []string{"main"}, SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700"})
	if err != nil {
		t.Fatal(err)
	}
	result := object(t, raw)
	bindings := result["selection_entities"].(map[string]any)
	ids := result["ids"].(map[string]any)
	known := map[string]string{"workflows": "workflows", "swarm": "swarms", "product": "product_stories", "assistant": "assistant_threads", "loops": "goal_loops", "scheduled-tasks": "scheduled_tasks", "mission-control": "work_items", "proof": "proof_packs", "canvas": "canvas_scenes", "brokers": "broker_clusters", "aws.sqs": "aws_sqs", "aws.logs": "aws_logs", "skills-lab": "skills", "context-library.skills": "context_skills", "context-library.souls": "context_souls", "context-library.context": "context_files", "history": "history_entries", "insights": "insight_reports", "run-with-otto": "run_with_otto"}
	for page, kind := range known {
		binding, ok := bindings[page].(map[string]any)
		if !ok || binding["kind"] != kind {
			t.Fatalf("real source selection producer %s missing/wrong binding", page)
		}
		if _, ok = binding["account"]; ok {
			t.Fatal("global source selection invented account scope")
		}
		if _, ok = binding["region"]; ok {
			t.Fatal("global source selection invented region scope")
		}
	}
	for _, opaque := range []string{"aws_sqs", "aws_logs", "skills", "context_skills", "context_souls", "context_files", "history_entries", "insight_reports", "run_with_otto"} {
		if _, ok := ids[opaque]; ok {
			t.Fatal("opaque UI convenience selection fabricated relational identity inventory")
		}
	}
	assertTree(t, f)
}
