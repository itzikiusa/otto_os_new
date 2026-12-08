package workflows

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowGameSourceScaffoldIsExplicitAndPreservesAssets(t *testing.T) {
	for _, tc := range []struct{ kind, want string }{{"slots", `"reels":5`}, {"crash", `"max_multiplier":1000.0`}, {"scratch", `"panels":9`}, {"unknown", `"reels":5`}} {
		params, _ := json.Marshal(map[string]any{"game": tc.kind})
		out, logs := workflowGameScaffold(Node{Params: params}, json.RawMessage(`{"outputs":{"n":18446744073709551615}}`))
		for _, part := range []string{`"engine":"otto-games/0.1 (scaffold)"`, `"note":"Scaffold build: wire a real game engine here."`, `"n":18446744073709551615`, `"game":"` + tc.kind + `"`, tc.want} {
			if !strings.Contains(string(out), part) {
				t.Fatal(string(out), part)
			}
		}
		if len(logs) != 1 || logs[0] != "assembled "+tc.kind+" game (scaffold)" {
			t.Fatal(logs)
		}
	}
	out, _ := workflowGameScaffold(Node{}, json.RawMessage(`{"outputs":null,"other":1}`))
	if !strings.Contains(string(out), `"assets":null`) {
		t.Fatal(string(out))
	}
}
func TestWorkflowVerifierActualPrivateFileBoundaryAndSourceScaffoldFallback(t *testing.T) {
	file := filepath.Join(t.TempDir(), "game.html")
	for _, size := range []int{0, 1500, 1501} {
		if e := os.WriteFile(file, []byte(strings.Repeat("x", size)), 0600); e != nil {
			t.Fatal(e)
		}
		input, _ := json.Marshal(map[string]any{"play_url": "/games/private", "game_path": file, "playable": false})
		out, logs, e := workflowVerifyGame(input)
		if size <= 1500 {
			if e == nil || !strings.Contains(e.Error(), "exists=true, non_trivial=false") {
				t.Fatal(size, e)
			}
		} else {
			if e != nil || len(logs) != 1 || logs[0] != "game verified playable" || !strings.Contains(string(out), `"playable":true`) || !strings.Contains(string(out), `"name":"agent_self_test_playable","passed":false`) {
				t.Fatal(string(out), logs, e)
			}
		}
	}
	input, _ := json.Marshal(map[string]any{"play_url": "", "game_path": file + "missing", "playable": true})
	if _, _, e := workflowVerifyGame(input); e == nil || !strings.Contains(e.Error(), "exists=false, non_trivial=false") {
		t.Fatal(e)
	}
	out, logs, e := workflowVerifyGame(json.RawMessage(`{"build":null}`))
	if e != nil || !strings.Contains(string(out), `"build":null`) || !strings.Contains(string(out), `"note":"Scaffold verifier: replace with the real certifier."`) || logs[0] != "verification passed (scaffold)" {
		t.Fatal(string(out), logs, e)
	}
}

func TestWorkflowVerifierActualDriverReadsOnlyPrivateFixtureFile(t *testing.T) {
	s, store, _, _ := workflowService(t)
	file := filepath.Join(t.TempDir(), "built.html")
	if e := os.WriteFile(file, []byte(strings.Repeat("x", 1501)), 0600); e != nil {
		t.Fatal(e)
	}
	wf, e := store.Create(context.Background(), "w", "Verify actual file", "", "", Graph{Nodes: []Node{{ID: "verify", Kind: "verifier"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	input, _ := json.Marshal(map[string]any{"game_path": file, "play_url": "/games/private", "playable": false})
	run, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: input})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	awaitOwnedExit(t, s, run.ID)
	if got.Status != RunSuccess || !strings.Contains(string(got.Nodes[0].Output), `"playable":true`) {
		t.Fatal(got)
	}
}
