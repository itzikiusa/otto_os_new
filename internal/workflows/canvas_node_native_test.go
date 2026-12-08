//go:build (darwin || linux) && cgo

package workflows

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/sessionmodel"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowCanvasPrivateManagedTranscriptAndArtifact(t *testing.T) {
	s, store, manager, _ := managedWorkflowFixture(t, "claude", "private-canvas")
	node := Node{ID: "../../../../tmp/x", Kind: "canvas", Params: json.RawMessage(`{"provider":"claude","mode":"d2","prompt":"Create the private test diagram"}`)}
	wf, e := store.Create(context.Background(), "w", "Actual canvas artifact", "", "", Graph{Nodes: []Node{node}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{"n":18446744073709551615}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	awaitOwnedExit(t, s, run.ID)
	if got.Status != RunSuccess || len(got.Nodes) != 1 || len(got.Nodes[0].Sessions) != 1 {
		t.Fatal(got)
	}
	var artifact canvasArtifact
	if e := json.Unmarshal(got.Nodes[0].Output, &artifact); e != nil || !artifact.Written || artifact.Mode != "d2" || artifact.Diagram != "東京 -> leaf" || artifact.SceneID != "workflow-canvas/"+run.ID+"/tmp-x.d2" || artifact.SessionID != got.Nodes[0].Sessions[0] {
		t.Fatal(string(got.Nodes[0].Output), e)
	}
	if artifact.Path != filepath.Join(s.o.DataDir, filepath.FromSlash(artifact.SceneID)) {
		t.Fatal(artifact)
	}
	content, e := os.ReadFile(artifact.Path)
	if e != nil || string(content) != artifact.Diagram {
		t.Fatal(string(content), e)
	}
	if !strings.Contains(strings.Join(got.Nodes[0].Logs, "\n"), "canvas: d2 diagram (14 bytes)") {
		t.Fatal(got.Nodes[0].Logs)
	}
	row, e := manager.Get(context.Background(), artifact.SessionID)
	if e != nil || row.Status != sessionmodel.Reconnectable || manager.LiveCount() != 0 {
		t.Fatal(row, e, manager.LiveCount())
	}
	if strings.Contains(strings.Join(got.Nodes[0].Logs, "\n"), "handoff file missing") {
		t.Fatal("source no-handoff node emitted warning", got.Nodes[0].Logs)
	}
}
