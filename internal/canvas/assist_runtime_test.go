package canvas

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/core"
	"otto/internal/orderedjson"
)

func assistDoc(t *testing.T, raw string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceRejectedTurnCannotOverwriteActiveAgentFile(t *testing.T) {
	id := core.NewID()
	path := filepath.Join(t.TempDir(), "canvas.d2")
	claim := canvasSceneSlots.Claim(id)
	if claim == nil {
		t.Fatal("first claim")
	}
	defer claim.Close()
	if e := writeSceneSource(path, "agent work in progress"); e != nil {
		t.Fatal(e)
	}
	if second := canvasSceneSlots.Claim(id); second != nil {
		second.Close()
		t.Fatal("second turn admitted before load")
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != "agent work in progress" {
		t.Fatal(string(b), e)
	}
}
func TestSourceScratchWriteFailureIsReportedAndReleasesOwnership(t *testing.T) {
	id := core.NewID()
	claim := canvasSceneSlots.Claim(id)
	if e := writeSceneSource(filepath.Join(t.TempDir(), "absent", "canvas.d2"), "source"); e == nil {
		t.Fatal("missing parent accepted")
	}
	claim.Close()
	next := canvasSceneSlots.Claim(id)
	if next == nil {
		t.Fatal("failed preparation retained ownership")
	}
	next.Close()
}
func TestSourceRejectedDatabaseWriteNeverReportsUnpersistedSuccess(t *testing.T) {
	f := canvasRepoFixture(t)
	s := newCanvasScene(t, f, `{"format":"d2","source":"a -> b","viewport":{"x":1}}`)
	if _, e := f.store.Writer.Exec(`CREATE TRIGGER reject_canvas_assist BEFORE UPDATE ON canvas_scenes BEGIN SELECT RAISE(ABORT,'private fixture'); END`); e != nil {
		t.Fatal(e)
	}
	note := ""
	if _, e := commitAssistDoc(context.Background(), f.repo, s, "a -> b", assistDoc(t, `{"format":"d2","source":"a -> changed"}`), &note); e == nil {
		t.Fatal("failed commit reported success")
	}
	row, e := f.repo.Get(context.Background(), s.ID)
	if e != nil || row.DocJSON != s.DocJSON {
		t.Fatal(row, e)
	}
}
func TestSourceMetadataConflictPreservesFreshDocumentFields(t *testing.T) {
	f := canvasRepoFixture(t)
	s := newCanvasScene(t, f, `{"format":"d2","source":"a -> b","viewport":{"x":1}}`)
	if _, e := f.repo.Update(context.Background(), s.ID, SceneUpdate{Title: ptr("Renamed"), DocJSON: ptr(`{"format":"d2","source":"a -> b","viewport":{"x":77}}`)}); e != nil {
		t.Fatal(e)
	}
	note := ""
	v, e := commitAssistDoc(context.Background(), f.repo, s, "a -> b", assistDoc(t, `{"format":"d2","source":"a -> changed","viewport":{"x":1}}`), &note)
	if e != nil {
		t.Fatal(e)
	}
	if currentSource(v, "d2") != "a -> changed" || canvasValue(canvasValue(v, "viewport"), "x") == nil {
		t.Fatal(v)
	}
	raw, _ := orderedjson.Marshal(canvasValue(v, "viewport"))
	if string(raw) != `{"x":77}` {
		t.Fatal(string(raw))
	}
	row, e := f.repo.Get(context.Background(), s.ID)
	if e != nil || row.Title != "Renamed" {
		t.Fatal(row, e)
	}
}
func TestSourceConcurrentManualSourceEditWinsWithExplanation(t *testing.T) {
	f := canvasRepoFixture(t)
	s := newCanvasScene(t, f, `{"format":"d2","source":"a -> b"}`)
	manual := `{"format":"d2","source":"manual"}`
	patchCanvas(t, f, s.ID, manual)
	for _, oldNote := range []string{"", "agent note"} {
		note := oldNote
		v, e := commitAssistDoc(context.Background(), f.repo, s, "a -> b", assistDoc(t, `{"format":"d2","source":"agent"}`), &note)
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := orderedjson.Marshal(v)
		if string(raw) != manual || !strings.Contains(note, "NOT applied") || oldNote != "" && !strings.HasSuffix(note, "\n\nagent note") {
			t.Fatal(string(raw), note)
		}
	}
}
func TestSourceAgentFileReadEnforcesSceneByteBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "canvas.d2")
	file, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	if e = file.Truncate(SceneBodyLimit + 1); e != nil {
		t.Fatal(e)
	}
	file.Close()
	_, e = readAgentSource(path)
	requireKind(t, e, core.PayloadTooLarge)
}
func TestSourceReplacementSessionIsPersistedForNextTurn(t *testing.T) {
	f := canvasRepoFixture(t)
	s := newCanvasScene(t, f, `{}`)
	if e := f.repo.SetSession(context.Background(), s.ID, "deleted-session"); e != nil {
		t.Fatal(e)
	}
	row, e := f.repo.Get(context.Background(), s.ID)
	if e != nil {
		t.Fatal(e)
	}
	rememberSession(context.Background(), f.repo, *row, "replacement-session")
	row, e = f.repo.Get(context.Background(), s.ID)
	if e != nil || row.SessionID == nil || *row.SessionID != "replacement-session" {
		t.Fatal(row, e)
	}
}
func TestSourceStoppingAssistRestoresCurrentManualContentAndFormat(t *testing.T) {
	f := canvasRepoFixture(t)
	s := newCanvasScene(t, f, `{"format":"d2","source":"a -> b"}`)
	patchCanvas(t, f, s.ID, `{"format":"mermaid","source":"flowchart TD\n manual"}`)
	dir := t.TempDir()
	doc, result, e := stoppedDocument(context.Background(), f.repo, s.ID, dir)
	if e != nil {
		t.Fatal(e)
	}
	if docFormat(doc) != "mermaid" || result.Mermaid == nil || *result.Mermaid != "flowchart TD\n manual" || result.Note != "Stopped — your saved changes were preserved." {
		t.Fatal(doc, result)
	}
	raw, e := os.ReadFile(filepath.Join(dir, "canvas.mermaid"))
	if e != nil || string(raw) != "flowchart TD\n manual" {
		t.Fatal(string(raw), e)
	}
}
func TestSourceResolvePrefersEditedFileThenReply(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "canvas.mermaid")
	if e := os.WriteFile(path, []byte("flowchart TD\n  A-->B\n  B-->C"), 0600); e != nil {
		t.Fatal(e)
	}
	got, e := resolveSource(path, "flowchart TD\n", "mermaid", newAssistResult())
	if e != nil || !strings.Contains(got, "B-->C") {
		t.Fatal(got, e)
	}
	if e = os.WriteFile(path, []byte("flowchart TD\n"), 0600); e != nil {
		t.Fatal(e)
	}
	r := newAssistResult()
	r.Mermaid = ptr("flowchart LR\n  X-->Y")
	got, e = resolveSource(path, "flowchart TD\n", "mermaid", r)
	if e != nil || !strings.Contains(got, "X-->Y") {
		t.Fatal(got, e)
	}
	b, e := os.ReadFile(path)
	if e != nil || !strings.Contains(string(b), "X-->Y") {
		t.Fatal(string(b), e)
	}
	path = filepath.Join(dir, "canvas.d2")
	if e = os.WriteFile(path, []byte("direction: right\n"), 0600); e != nil {
		t.Fatal(e)
	}
	r = newAssistResult()
	r.D2 = ptr("direction: right\na -> b: hi")
	got, e = resolveSource(path, "direction: right\n", "d2", r)
	if e != nil || !strings.Contains(got, "a -> b: hi") {
		t.Fatal(got, e)
	}
	b, e = os.ReadFile(path)
	if e != nil || !strings.Contains(string(b), "a -> b: hi") {
		t.Fatal(string(b), e)
	}
}
func TestAssistLexicalSceneJoinAndOrdinarySymlinkWrites(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"/outside", "../x", "a/../x", "a\x00b"} {
		if _, ok := confineSceneDir(root, bad); ok {
			t.Fatal(bad)
		}
	}
	for _, safe := range []string{"", ".", "./a", "a//b", "C:drive", "a\\b"} {
		if _, ok := confineSceneDir(root, safe); !ok {
			t.Fatal(safe)
		}
	}
	// Source lexical checking permits symlink targets. Every target below is
	// private and owned by this fixture; ordinary writes preserve this quirk.
	target := filepath.Join(t.TempDir(), "target")
	if e := os.WriteFile(target, []byte("before"), 0600); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "canvas.d2")
	if e := os.Symlink(target, path); e != nil {
		t.Fatal(e)
	}
	if e := writeSceneSource(path, "after"); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(target)
	if e != nil || string(b) != "after" {
		t.Fatal(string(b), e)
	}
}
