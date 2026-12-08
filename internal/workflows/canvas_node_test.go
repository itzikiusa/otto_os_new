package workflows

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceWorkflowCanvasExtensionAndPathAssertions(t *testing.T) {
	for mode, want := range map[string]string{"excalidraw": "json", "d2": "d2", "mermaid": "mmd", "sequence": "mmd"} {
		if got := CanvasNodeExt(mode); got != want {
			t.Fatal(mode, got)
		}
	}
	for id, want := range map[string]string{"canvas_1": "workflow-canvas/r1/canvas_1.mmd", "../../../../tmp/x": "workflow-canvas/r1/tmp-x.mmd", "..": "workflow-canvas/r1/step.mmd", ".hidden": "workflow-canvas/r1/hidden.mmd", "白_1": "workflow-canvas/r1/白_1.mmd"} {
		if got := CanvasRel("r1", id, "mmd"); got != want {
			t.Fatal(id, got, want)
		}
	}
}
func TestSourceWorkflowCanvasFenceFallbackAndEmpty(t *testing.T) {
	for _, tc := range []struct {
		text, lang, want string
		found            bool
	}{{"before ```mermaid\n A-->B \n``` after", "mermaid", "A-->B", true}, {"```python\nx\n```", "mermaid", "python\nx", true}, {"```python\nx\n``` later ```mermaid\n y \n```", "mermaid", "y", true}, {"```mermaid\n\n```", "mermaid", "", true}, {"plain", "mermaid", "", false}, {"```mermaid missing end", "mermaid", "", false}} {
		got, ok := ExtractCanvasCodeBlock(tc.text, tc.lang)
		if got != tc.want || ok != tc.found {
			t.Fatal(tc, got, ok)
		}
	}
}
func TestWorkflowCanvasPromptUsesSourceRulesAndOwnedFiles(t *testing.T) {
	node := Node{ID: "canvas", Kind: "canvas", Params: json.RawMessage(`{"mode":"d2","prompt":"Source prompt","model":" x "}`)}
	spec, mode, e := BuildCanvasTurn(AgentTurnInput{WorkflowName: "W", RunID: "R", Node: node, Input: json.RawMessage(`{"n":18446744073709551615,"working_directory":"~/owned"}`), RunCWD: "/fallback", Home: "/private", DefaultProvider: "fixture", StuckAfter: time.Minute})
	if e != nil || mode != "d2" || spec.Request.CWD != "/private/owned" || spec.Request.Provider != "fixture" || spec.Options.DoneFile != nil || !spec.Options.Oracle || !strings.Contains(spec.Request.Prompt, "Produce a d2 diagram. Source prompt\nReply with ONLY a ```d2 code block.") || !strings.Contains(spec.Request.Prompt, "18446744073709551615") || !strings.HasSuffix(spec.Request.Prompt, WorkflowStepRules) {
		t.Fatal(spec, mode, e)
	}
	dir := t.TempDir()
	artifact := writeCanvasArtifact(dir, "R", "../../escape", "excalidraw", "not JSON")
	if !artifact.Written || artifact.SceneID != "workflow-canvas/R/escape.json" || !strings.HasPrefix(artifact.Path, dir+string(filepath.Separator)) {
		t.Fatal(artifact)
	}
	if raw, e := os.ReadFile(artifact.Path); e != nil || string(raw) != "not JSON" {
		t.Fatal(string(raw), e)
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if e := os.WriteFile(blocked, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	failed := writeCanvasArtifact(blocked, "R", "canvas", "mermaid", "A-->B")
	if failed.Written || failed.Diagram != "A-->B" || failed.Mode != "mermaid" {
		t.Fatal(failed)
	}
	if raw, e := os.ReadFile(blocked); e != nil || string(raw) != "keep" {
		t.Fatal(string(raw), e)
	}
}
func TestCanvasWorkflowWithoutActualManagedHostIsExplicit(t *testing.T) {
	s, store, _, _ := workflowService(t)
	wf, e := store.Create(context.Background(), "w", "Canvas", "", "", Graph{Nodes: []Node{{ID: "canvas", Kind: "canvas"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "actual managed agent host unavailable") {
		t.Fatal(got)
	}
}
