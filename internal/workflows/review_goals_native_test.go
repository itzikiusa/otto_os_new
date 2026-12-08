//go:build (darwin || linux) && cgo

package workflows

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/agentrun"
	"otto/internal/meta"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkflowReviewActualManagedGoalsBlendAndProviderModelSource(t *testing.T) {
	s, store, host, repo, root := workflowReviewNativeFixture(t)
	if e := os.WriteFile(filepath.Join(root, "a.rs"), []byte("let source_anchor = old_call();\n"), 0600); e != nil {
		t.Fatal(e)
	}
	workflowFixtureGit(t, root, "add", "a.rs")
	workflowFixtureGit(t, root, "commit", "-m", "private goals base")
	if e := os.WriteFile(filepath.Join(root, "a.rs"), []byte("let source_anchor = verify_call();\n"), 0600); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	script := filepath.Join(t.TempDir(), "private-goals-tui")
	shell := `#!/bin/sh
exe=$1
shift
stty -icanon min 1 time 0
exec "$exe" '-test.run=^TestWorkflowReviewProviderProcessHelper$' -- "$@"
`
	if e = os.WriteFile(script, []byte(shell), 0700); e != nil {
		t.Fatal(e)
	}
	folder := filepath.Join(transcript.DefaultClaudeRoot(host.Home), transcript.EncodeCWD(root))
	if e := os.MkdirAll(folder, 0700); e != nil {
		t.Fatal(e)
	}
	args := []string{exe, folder, "{sid}", "{cwd}"}
	s.o.Agents.Providers.Reload(map[string]meta.ProviderOverride{"claude": {Cmd: script, Args: args, ResumeArgs: args}})
	s.Close()
	options := s.o
	options.Reviews = host
	owned, e := NewService(options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(owned.Close)
	params := encodeRaw(map[string]any{"repo_id": repo, "worktree_path": root, "base": "main", "threshold": 85, "require_pass": true, "model": "must-not-forward-to-goals", "reviewers": []any{map[string]any{"lens": "private", "providers": []string{"claude"}}}, "summarizer": map[string]any{"provider": "claude"}, "goals": []string{"source invariant"}})
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "actual managed goals", "", "", Graph{Nodes: []Node{{ID: "review", Kind: "review_run", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := owned.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	// Source one-submit confirmation for each reviewer, summary and goals turn.
	deadline := time.Now().Add(3 * (agentrun.SubmitConfirmFor(1) + agentrun.IdleConfirm + 10*time.Second))
	var got WorkflowRun
	for time.Now().Before(deadline) {
		got, e = store.GetRun(ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if got.Status == RunSuccess || got.Status == RunError || got.Status == RunCanceled {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got.Status != RunSuccess || len(got.Nodes) != 1 {
		for _, n := range got.Nodes {
			for _, id := range n.ReviewIDs {
				r, err := host.Runtime.Repository().GetReview(ctx, id)
				t.Logf("actual Review before cleanup: %+v; error=%v", r, err)
			}
		}
		t.Fatal(got)
	}
	awaitOwnedExit(t, owned, run.ID)
	node := got.Nodes[0]
	fields := bindingFields(node.Output)
	if string(fields["review_score"]) != "80" || string(fields["goals_score"]) != "100" || string(fields["score"]) != "90" || string(fields["passed"]) != "true" || string(fields["coverage_complete"]) != "true" || len(node.Sessions) != 3 {
		t.Fatal(node, string(node.Output))
	}
	goalsFound := false
	for _, id := range node.Sessions {
		session, e := s.o.Agents.Manager.Get(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		metadata := bindingFields(session.Meta)
		if source, _ := stringSpec(metadata, "source"); source != "workflow" {
			continue
		}
		goalsFound = true
		if session.Provider != "claude" || session.ProviderSessionID == nil {
			t.Fatal(session)
		}
		if _, exists := metadata["model"]; exists {
			t.Fatal("source goals passes model None", string(session.Meta))
		}
		raw, e := os.ReadFile(filepath.Join(folder, "observed-"+*session.ProviderSessionID+".json"))
		if e != nil {
			t.Fatal(e)
		}
		var observed struct {
			Prompt, Cwd string
			Args        []string
		}
		if e = json.Unmarshal(raw, &observed); e != nil {
			t.Fatal(e)
		}
		if observed.Cwd != root || !strings.Contains(observed.Prompt, "Goals:\n- source invariant") || !strings.Contains(observed.Prompt, "repository at `"+root+"`") {
			t.Fatal(observed)
		}
		for _, arg := range observed.Args {
			if arg == "must-not-forward-to-goals" {
				t.Fatal(observed.Args)
			}
		}
	}
	if !goalsFound {
		t.Fatal("actual goals managed session not associated", node)
	}
}
