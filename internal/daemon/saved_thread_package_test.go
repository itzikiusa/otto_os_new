package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"otto/internal/telemetry"
)

func TestSavedThreadWorkerPlanWire(t *testing.T) {
	saved := SavedThreadResume{ID: "local-public-id", Owner: "local-owner", Workspace: "local-workspace",
		Provider: "codex", NativeThreadID: "fake-th-saved", CWD: "/private/fixture",
		Model: "fake-model", Effort: "high", AccessMode: "approval-required"}
	facts, err := savedCodexFacts(saved)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, reply string
		ok          bool
	}{
		{"current", `{"version":1,"output":{"threadId":"fake-th-saved","cwd":"/private/fixture","sandbox":"read-only","approvalPolicy":"untrusted","excludeTurns":true,"model":"fake-model"}}`, true},
		{"old", `{"version":1,"error":"invalid worker request"}`, false},
		{"identity", `{"version":1,"output":{"threadId":"fake-th-other","cwd":"/private/fixture","sandbox":"read-only","approvalPolicy":"untrusted","excludeTurns":true,"model":"fake-model"}}`, false},
		{"duplicate", `{"version":1,"output":{"threadId":"fake-th-other","threadId":"fake-th-saved","cwd":"/private/fixture","sandbox":"read-only","approvalPolicy":"untrusted","excludeTurns":true,"model":"fake-model"}}`, false},
		{"unexpected config", `{"version":1,"output":{"threadId":"fake-th-saved","cwd":"/private/fixture","sandbox":"read-only","approvalPolicy":"untrusted","excludeTurns":true,"model":"fake-model","config":{}}}`, false},
		{"unexpected telemetry", `{"version":1,"telemetry":{},"error":"invalid worker request"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan, err := acceptSavedCodexPlan([]byte(c.reply+"\n"), facts)
			if (err == nil) != c.ok || (plan != nil) != c.ok {
				t.Fatalf("protocol accepted or rejected the wrong reply: %v", err)
			}
		})
	}
}

func TestSavedThreadWorkerConsentAndPrivacy(t *testing.T) {
	parent := telemetry.NewSpanRecord("http.post.runtime-sessions..id..reopen", "threads", 0)
	reply := []byte(`{"version":1,"output":{"threadId":"fake-th-saved","cwd":"/private/fixture","sandbox":"read-only","approvalPolicy":"untrusted","excludeTurns":true}}` + "\n")
	facts := codexPlanFacts{CWD: "/private/fixture", ThreadID: "fake-th-saved", Approval: "untrusted", Sandbox: "read-only"}
	for _, enabled := range []bool{false, true} {
		sink := &savedPlannerTraceSink{enabled: enabled}
		ctx := telemetry.Scope(context.Background(), sink, parent)
		plan, err := measureSavedCodexPlan(ctx, facts, func(_ context.Context, frame []byte) ([]byte, error) {
			var object map[string]any
			if err := json.Unmarshal(frame, &object); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"version": float64(1), "input": map[string]any{"codex_resume": map[string]any{
				"cwd": facts.CWD, "thread_id": facts.ThreadID, "approval_policy": facts.Approval, "sandbox": facts.Sandbox, "model": nil,
			}}}
			if !reflect.DeepEqual(object, want) {
				t.Fatal("planning frame carried more than approved routing data")
			}
			return reply, nil
		})
		if err != nil || plan == nil || (len(sink.spans) == 1) != enabled {
			t.Fatalf("planner consent result enabled=%v spans=%d error=%v", enabled, len(sink.spans), err)
		}
		if enabled {
			s := sink.spans[0]
			if s.Name != "plugin.threads.codex_resume" || len(s.Attributes) != 0 ||
				s.TraceID != parent.TraceID || s.ParentSpanID == nil || *s.ParentSpanID != parent.SpanID {
				t.Fatal("wrong planner trace envelope or leaked attributes")
			}
		}
	}
}

type savedPlannerTraceSink struct {
	enabled bool
	spans   []telemetry.SpanRecord
}

func (s *savedPlannerTraceSink) Enabled() bool { return s.enabled }
func (s *savedPlannerTraceSink) Record(record telemetry.SpanRecord) {
	s.spans = append(s.spans, record)
}
