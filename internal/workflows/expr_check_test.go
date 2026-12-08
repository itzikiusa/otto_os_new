package workflows

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceNestedExprCheckCarriesFeedbackAndStopsAtSecondPass(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rule  string
		start Node
	}{
		{"signed_two_round_graph", "iteration >= 2", Node{ID: "start", Kind: "log", Name: "Start"}},
		{"signed_expression_context", "iteration >= 2 && input.target == 2 && last.target == 0 && steps.work.target == 0",
			Node{ID: "start", Kind: "transform", Name: "Start", Params: json.RawMessage(`{"json":{"target":0}}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, store, _, dir := workflowService(t)
			if s.o.Agents != nil || s.o.Providers != nil || s.o.Reviews != nil ||
				s.o.Channels != nil || s.o.Delivery != nil || s.o.GraphOrder != nil {
				t.Fatal("rule-only fixture unexpectedly contains an external or alternate execution path")
			}
			graph := exprCheckFixtureGraph(tc.start, "expr", tc.rule, false, nil)
			wf, err := store.Create(ctx, "w", "Rule-only check", "", "", graph, "u")
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.Start(ctx, StartRequest{
				WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{"target":2}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			final := awaitWorkflow(t, store, r.ID)
			awaitOwnedExit(t, s, r.ID)
			if final.ID != r.ID || final.WorkflowID != wf.ID || final.WorkflowVersion == nil || *final.WorkflowVersion != 1 ||
				final.Status != RunSuccess || final.Hold != nil || len(final.Nodes) != 2 {
				t.Fatalf("expected original successful v1 with no hold, got %s: %v", final.Status, final.Error)
			}
			var loop struct {
				Iterations uint64            `json:"iterations"`
				Satisfied  bool              `json:"satisfied"`
				History    []json.RawMessage `json:"history"`
			}
			if err := json.Unmarshal(final.Nodes[1].Output, &loop); err != nil ||
				final.Nodes[1].NodeID != "goal" || !loop.Satisfied || loop.Iterations != 2 || len(loop.History) != 2 {
				t.Fatalf("expected exactly two completed rounds: %s, %v", final.Nodes[1].Output, err)
			}
			checkpoints, err := store.Checkpoints(ctx, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantKinds := map[string]string{
				"goal": "loop", "goal#1.0": "log", "goal#1.1": "check", "goal#1.2": "log",
				"goal#2.0": "log", "goal#2.1": "check",
			}
			if len(checkpoints) != len(wantKinds) {
				t.Fatalf("expected exact round checkpoints including after in round 1 only, got %d", len(checkpoints))
			}
			byID := make(map[string]WorkflowCheckpoint, len(checkpoints))
			for _, cp := range checkpoints {
				if wantKinds[cp.NodeID] != cp.Kind || cp.Status != NodeSuccess || cp.Attempts != 1 {
					t.Fatalf("unexpected persisted attempt %s kind=%s status=%s attempts=%d", cp.NodeID, cp.Kind, cp.Status, cp.Attempts)
				}
				byID[cp.NodeID] = cp
			}

			first := readExprCheckFixtureResult(t, byID["goal#1.1"])
			second := readExprCheckFixtureResult(t, byID["goal#2.1"])
			if first.Verdict != "continue" || first.AllMet || first.Met != 0 || first.Total != 1 ||
				first.ProgressPct != 0 || first.RepeatedFailures != 1 || first.RepeatSignature == "" {
				t.Fatalf("expected one unmet first-round check, got %+v", first)
			}
			if second.Verdict != "achieved" || !second.AllMet || second.Met != 1 || second.Total != 1 ||
				second.ProgressPct != 100 || second.RepeatedFailures != 0 || second.RepeatSignature != "" {
				t.Fatalf("expected second-round success, got %+v", second)
			}
			if first.Criteria[0].Met || !second.Criteria[0].Met ||
				first.Criteria[0].Evidence != tc.rule+" is false" || second.Criteria[0].Evidence != tc.rule+" is true" ||
				first.FeedbackMD != "- Not met: second try — "+first.Criteria[0].Evidence+"\n" {
				t.Fatal("missing rule evidence or agreed feedback")
			}
			if tc.name == "signed_two_round_graph" && first.RepeatSignature != `[["two","iteration >= 2 is false","iteration = 1 (target 2)"]]` {
				t.Fatal("first Check did not retain the signed repeat signature")
			}
			for i, result := range []exprCheckFixtureResult{first, second} {
				iteration := float64(i + 1)
				progress := result.Criteria[0].Progress
				if progress == nil || progress.Value == nil || *progress.Value != iteration ||
					progress.Target == nil || *progress.Target != 2 || progress.Values["iteration"] != iteration ||
					(i == 0 && progress.Label == nil) || (i == 1 && progress.Label != nil) {
					t.Fatal("stored Check rule progress did not capture the actual round")
				}
			}
			var secondWork struct {
				Iteration  uint64 `json:"_iteration"`
				FeedbackMD string `json:"feedback_md"`
			}
			if err := json.Unmarshal(byID["goal#2.0"].Input, &secondWork); err != nil ||
				secondWork.Iteration != 2 || secondWork.FeedbackMD != first.FeedbackMD {
				t.Fatal("second Work did not receive the exact stored first Check feedback")
			}
			// Closed owned files are a separate witness from saved Check output
			// and the round-two Work input checked above.
			assertExprCheckHandoffFiles(t, dir, r.ID, tc.rule)
		})
	}
}

func assertExprCheckHandoffFiles(t *testing.T, dataDir, runID, rule string) {
	t.Helper()
	dir := filepath.Join(dataDir, "workflow-context", runID)
	const table = "| Criterion | Check | Result | Evidence |\n|---|---|---|---|\n"
	for _, tc := range []struct {
		base, heading, row, verdict string
	}{
		{"step2-check-iter1", "**0 of 1 criteria met** · verdict continue",
			"| second try | rule | Not met | " + rule + " is false |\n", "continue"},
		{"step2-check-iter2", "**1 of 1 criteria met** · verdict achieved",
			"| second try | rule | Met | " + rule + " is true |\n", "achieved"},
	} {
		md, err := os.ReadFile(filepath.Join(dir, tc.base+".md"))
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(filepath.Join(dir, tc.base+".md"))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatalf("expected a private regular Check handoff: %v", err)
		}
		want := tc.heading + "\n\n" + table + tc.row
		if string(md) != want {
			t.Fatalf("unexpected saved Check table %s: %q", tc.base, md)
		}
		raw, err := os.ReadFile(filepath.Join(dir, tc.base+".output.json"))
		if err != nil {
			t.Fatal(err)
		}
		if report := readExprCheckFixtureResult(t, WorkflowCheckpoint{Output: raw}); report.Verdict != tc.verdict {
			t.Fatalf("unexpected separately saved Check JSON verdict: %s", report.Verdict)
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "step2-check-iter*.md"))
	if err != nil || len(files) != 2 {
		t.Fatalf("expected exactly two Check handoffs, got %d: %v", len(files), err)
	}
	temps, err := filepath.Glob(filepath.Join(dir, ".check-handoff-*"))
	if err != nil || len(temps) != 0 {
		t.Fatalf("check handoff temporary file survived owned driver completion: %v", err)
	}
}

func TestNestedExprCheckRefusesUnsupportedModes(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		review     bool
		loop       map[string]any
		want       string
	}{
		{"command", "command", false, nil, "only expr criteria are supported"},
		{"human", "human", false, nil, "only expr criteria are supported"},
		{"evaluator", "agent", false, nil, "only expr criteria are supported"},
		{"unknown", "unknown", false, nil, "only expr criteria are supported"},
		{"final_review", "expr", true, nil, "completion review is unsupported"},
		{"hold", "expr", false, map[string]any{"hold_when_unmet": true}, "hold_when_unmet is unsupported"},
		{"repeat_stop", "expr", false, map[string]any{"stop_on_repeat_failure": true}, "stop_on_repeat_failure is unsupported"},
		{"active_time", "expr", false, map[string]any{"max_active_s": 900}, "max_active_s is unsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := exprCheckFixtureGraph(Node{ID: "start", Kind: "log"}, tc.mode, "iteration >= 2", tc.review, tc.loop)
			for _, issue := range Validate(graph) {
				if strings.Contains(issue.Message, tc.want) {
					return
				}
			}
			t.Fatalf("expected explicit refusal: %s", tc.want)
		})
	}
	graph := Graph{Nodes: []Node{{ID: "check", Kind: "check", Params: json.RawMessage(`{"criteria":[{"id":"two","text":"second try","verify":"expr","expr":"true"}]}`)}}}
	issues := Validate(graph)
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "only inside a loop") {
		t.Fatalf("unexpected top-level Check admission %v", issues)
	}
}

func exprCheckFixtureGraph(start Node, mode, expression string, finalReview bool, loop map[string]any) Graph {
	params := map[string]any{
		"max_iterations": 3,
		"steps": []map[string]any{
			{"kind": "log", "name": "work"},
			{"kind": "check", "name": "check", "params": map[string]any{
				"criteria":     []map[string]string{{"id": "two", "text": "second try", "verify": mode, "expr": expression}},
				"final_review": finalReview,
			}},
			{"kind": "log", "name": "after"},
		},
	}
	for k, v := range loop {
		params[k] = v
	}
	return Graph{
		Nodes: []Node{start, {ID: "goal", Kind: "loop", Name: "Goal", Params: encodeRaw(params)}},
		Edges: []Edge{{ID: "start-goal", Source: "start", Target: "goal"}},
	}
}

type exprCheckFixtureResult struct {
	Verdict          string `json:"verdict"`
	AllMet           bool   `json:"all_met"`
	Met              int    `json:"met"`
	Total            int    `json:"total"`
	ProgressPct      int    `json:"progress_pct"`
	RepeatedFailures int    `json:"repeated_failures"`
	RepeatSignature  string `json:"repeat_signature"`
	FeedbackMD       string `json:"feedback_md"`
	Criteria         []struct {
		ID         string `json:"id"`
		Verify     string `json:"verify"`
		VerifiedBy string `json:"verified_by"`
		Evidence   string `json:"evidence"`
		Met        bool   `json:"met"`
		Progress   *struct {
			Value  *float64           `json:"value"`
			Target *float64           `json:"target"`
			Label  *string            `json:"label"`
			Values map[string]float64 `json:"values"`
		} `json:"progress"`
	} `json:"criteria"`
}

func readExprCheckFixtureResult(t *testing.T, checkpoint WorkflowCheckpoint) exprCheckFixtureResult {
	t.Helper()
	var got exprCheckFixtureResult
	if err := json.Unmarshal(checkpoint.Output, &got); err != nil ||
		len(got.Criteria) != 1 || got.Criteria[0].ID != "two" || got.Criteria[0].Verify != "expr" || got.Criteria[0].VerifiedBy != "rule" {
		t.Fatalf("unexpected persisted Check result: %s, %v", checkpoint.Output, err)
	}
	return got
}
