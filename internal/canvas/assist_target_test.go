package canvas

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/excalidraw"
)

func canvasTargetFixture(t *testing.T, doc string) (*canvasHTTPFixture, *sceneTurn) {
	t.Helper()
	f, s, _ := canvasAssistFixture(t)
	scene := newCanvasScene(t, f.repoFixture, doc)
	scene.Provider = "fixture"
	ws, e := s.o.Workspaces.Get(context.Background(), scene.WorkspaceID)
	if e != nil {
		t.Fatal(e)
	}
	v := assistDoc(t, doc)
	format := docFormat(v)
	current := currentSource(v, format)
	view := current
	keep := excalidraw.Keep{}
	if format == "excalidraw" {
		view, keep = excalidraw.Split(current)
	}
	dir := t.TempDir()
	return f, &sceneTurn{service: s, scene: scene, ws: ws, user: f.users["editor"], request: "private target", dir: dir, path: filepath.Join(dir, fileName(format)), doc: v, format: format, current: current, view: view, keep: keep}
}
func TestAssistTargetUsesActualSharedTurnContractAndImmediateSessionEvent(t *testing.T) {
	f, target := canvasTargetFixture(t, `{"format":"d2","source":"a -> b"}`)
	sub := f.bus.Subscribe()
	defer sub.Close()
	target.scene.SessionID = ptr("existing")
	turn := target.Turn(target.Prompt())
	if turn.Request.Provider != "fixture" || turn.Request.CWD != target.dir || turn.Request.Title != "Canvas: Scene" || turn.Request.ExistingSessionID == nil || *turn.Request.ExistingSessionID != "existing" || turn.Request.StuckAfter != CanvasStuckAfter || turn.DoneFile != nil || turn.QuietDone != nil || target.TurnCap() != nil {
		t.Fatal(turn)
	}
	if string(turn.Request.Meta) != `{"source":"canvas_assist","scene_id":"`+target.scene.ID+`"}` {
		t.Fatal(string(turn.Request.Meta))
	}
	live := target.Live()
	if live.Path == nil || *live.Path != target.path || live.Cap != SceneBodyLimit || live.Every != agentrun.LivePoll || string(live.Base) != target.view {
		t.Fatal(live)
	}
	target.Report(agentrun.AssistState{Kind: agentrun.AssistRunning, SessionID: ptr("actual-ready")})
	event, e := sub.TryRecv()
	v, ok := event.(events.CanvasSessionStarted)
	if e != nil || !ok || v.SessionID != "actual-ready" || v.SceneID != target.scene.ID {
		t.Fatal(event, e)
	}
	target.Remember(context.Background(), "failed-session", false)
	row, e := f.repo.Get(context.Background(), target.scene.ID)
	if e != nil || row.SessionID != nil {
		t.Fatal(row, e)
	}
	target.Remember(context.Background(), "successful-session", true)
	row, e = f.repo.Get(context.Background(), target.scene.ID)
	if e != nil || row.SessionID == nil || *row.SessionID != "successful-session" {
		t.Fatal(row, e)
	}
}
func TestAssistTargetLiveDraftKeepsImagesWithoutPersistingAndApplyPublishesAcceptedDoc(t *testing.T) {
	doc := imageDoc([][2]string{{"image", "data:image/png;base64,cHJpdmF0ZQ=="}}, "original")
	f, target := canvasTargetFixture(t, doc)
	sub := f.bus.Subscribe()
	defer sub.Close()
	target.OnLive([]byte{0xff})
	if e, _ := sub.TryRecv(); e != nil {
		t.Fatal("invalid UTF8 emitted preview")
	}
	target.OnLive([]byte(`{"elements":[{"id":"new","type":"rectangle"}],"files":{}}`))
	event, e := sub.TryRecv()
	update, ok := event.(events.CanvasUpdated)
	if e != nil || !ok || !strings.Contains(string(update.Doc), "cHJpdmF0ZQ==") {
		t.Fatal(event, e)
	}
	row, e := f.repo.Get(context.Background(), target.scene.ID)
	if e != nil || strings.Contains(row.DocJSON, `new`) {
		t.Fatal("live preview persisted draft", row, e)
	}
	if e = target.Load(context.Background()); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(target.path)
	if e != nil || strings.Contains(string(b), "cHJpdmF0ZQ==") {
		t.Fatal("agent view leaked inline files", string(b), e)
	}
	proposal, e := target.Parse(context.Background(), "unchanged note")
	if e != nil || proposal.source != target.current {
		t.Fatal(proposal, e)
	}
	// A failed authoritative update cannot emit a successful final doc.
	if _, e = f.store.Writer.Exec(`CREATE TRIGGER reject_target BEFORE UPDATE ON canvas_scenes BEGIN SELECT RAISE(ABORT,'target rejected'); END`); e != nil {
		t.Fatal(e)
	}
	if _, e = target.Apply(context.Background(), sceneProposal{source: `{"elements":[]}`, note: "draft"}, "s"); e == nil {
		t.Fatal("write failure reported successful apply")
	}
	if event, _ := sub.TryRecv(); event != nil {
		t.Fatal("unpersisted success event", event)
	}
}
func TestAssistTargetManualFormatWinPreservesSourceResultQuirkAndActualEvent(t *testing.T) {
	f, target := canvasTargetFixture(t, `{"format":"d2","source":"before"}`)
	manual := `{"format":"mermaid","source":"flowchart TD\n manual"}`
	patchCanvas(t, f.repoFixture, target.scene.ID, manual)
	sub := f.bus.Subscribe()
	defer sub.Close()
	result, e := target.Apply(context.Background(), sceneProposal{source: "agent", note: "agent note"}, "s")
	if e != nil {
		t.Fatal(e)
	}
	// Source shapes result_for using the initial format even when a fresh manual
	// doc won in another format; the accepted CanvasUpdated doc remains fresh.
	if result.Format != "d2" || result.D2 == nil || *result.D2 != "flowchart TD\n manual" || !strings.Contains(result.Note, "NOT applied") {
		t.Fatal(result)
	}
	event, e := sub.TryRecv()
	update, ok := event.(events.CanvasUpdated)
	if e != nil || !ok || string(update.Doc) != manual {
		t.Fatal(event, e)
	}
	row, e := f.repo.Get(context.Background(), target.scene.ID)
	if e != nil || row.DocJSON != manual {
		t.Fatal(row, e)
	}
}
func TestAssistSourceReadUTF8BudgetAndReplyFallbackBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source")
	for _, tc := range []struct{ raw, want string }{{"\xff", "invalid utf-8 sequence of 1 bytes from index 0"}, {"x\xe2\x82", "incomplete utf-8 byte sequence from index 1"}, {"ok\xe2\x82\xff", "invalid utf-8 sequence of 2 bytes from index 2"}} {
		if e := os.WriteFile(path, []byte(tc.raw), 0600); e != nil {
			t.Fatal(e)
		}
		_, e := readAgentSource(path)
		if e == nil || e.Error() != "invalid: canvas source must be UTF-8: "+tc.want {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(path, []byte("base"), 0600); e != nil {
		t.Fatal(e)
	}
	r := newAssistResult()
	r.Mermaid = ptr(strings.Repeat("x", SceneBodyLimit+1))
	if _, e := resolveSource(path, "base", "mermaid", r); e == nil {
		t.Fatal("oversize reply accepted")
	}
	r = newAssistResult()
	r.Excalidraw = ptr(json.RawMessage(`{"elements":[]}`))
	got, e := resolveSource(path, "base", "excalidraw", r)
	if e != nil || got != `{"elements":[]}` {
		t.Fatal(got, e)
	}
}

func TestAssistDirectSourceValueErrorsDoNotAcquireSerdePathPrefix(t *testing.T) {
	const raw = `{"source":1e999}`
	const want = "invalid: json: number out of range at line 1 column 15"
	if _, e := decodeCanvasDoc(raw); e == nil || e.Error() != want {
		t.Fatalf("source direct Value error: got %v want %q", e, want)
	}
	// RawValue save is valid source input even though later Value materializing
	// it fails. Stop must retain direct serde_json::Error, not a field visitor's
	// serde_path_to_error prefix.
	f := canvasRepoFixture(t)
	scene := newCanvasScene(t, f, raw)
	if _, _, e := stoppedDocument(context.Background(), f.repo, scene.ID, t.TempDir()); e == nil || e.Error() != want {
		t.Fatalf("stop Value error: got %v want %q", e, want)
	}
}
