package product

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/memory"
	"otto/internal/productrepo"
	"testing"
)

func TestProductMemoryIngestUsesActualSharedMemoryCandidatesAndSourceGlobalLearning(t *testing.T) {
	o, _ := runtimeFixture(t)
	ctx := context.Background()
	if _, e := o.Store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Private Product Memory','/owned-product-memory','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	mem, e := memory.New(o.Store)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mem.Close)
	facade, e := NewProductMemory(mem)
	if e != nil {
		t.Fatal(e)
	}
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	q, e := o.Repository.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: "Which protocol?", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	answer := ptr("Use HTTPS")
	if _, e = o.Repository.UpdateQuestion(ctx, q.ID, productrepo.QuestionPatch{Status: ptr("answered"), Answer: &answer}); e != nil {
		t.Fatal(e)
	}
	for _, workspace := range []string{"ws", "foreign"} {
		if _, e = o.Repository.CreateLearning(ctx, productrepo.NewLearning{WorkspaceID: workspace, Kind: "rule", Title: workspace + " learning", Body: workspace + " retained", RefsJSON: "[]", CreatedBy: "owner"}); e != nil {
			t.Fatal(e)
		}
	}
	inactive, e := o.Repository.CreateLearning(ctx, productrepo.NewLearning{WorkspaceID: "ws", Kind: "rule", Title: "inactive", Body: "exclude", RefsJSON: "[]", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.UpdateLearning(ctx, inactive.ID, productrepo.LearningPatch{Active: ptr(false)}); e != nil {
		t.Fatal(e)
	}
	for i, summary := range []string{"Old summary should not be ingested", "Decision: choose HTTPS\nMust preserve version history", " "} {
		a, e := o.Repository.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: story.ID, Status: "done", CreatedBy: "owner"})
		if e != nil {
			t.Fatal(e)
		}
		if e = o.Repository.SetAnalysisStatus(ctx, a.ID, "done", &summary, true); e != nil {
			t.Fatal(e)
		}
		if _, e = o.Store.Writer.Exec(`UPDATE product_analyses SET created_at=? WHERE id=?`, []string{"2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z", "2026-01-03T00:00:00Z"}[i], a.ID); e != nil {
			t.Fatal(e)
		}
	}
	for _, body := range []string{"Old version body", "Latest version recap"} {
		if _, e = o.Repository.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "source", Title: "Version", BodyMD: body, CreatedBy: "owner"}); e != nil {
			t.Fatal(e)
		}
	}
	qa, _ := o.Repository.ListQuestions(ctx, story.ID)
	ls, _ := o.Repository.ListLearnings(ctx, true)
	as, _ := o.Repository.ListAnalyses(ctx, story.ID)
	vs, _ := o.Repository.ListVersions(ctx, story.ID)
	t.Logf("source candidates q=%+v learn=%+v analyses=%+v versions=%+v", qa, ls, as, vs)
	n, e := facade.IngestStory(ctx, o.Repository, "ws", story.ID, "owner")
	if e != nil || n != 5 {
		t.Fatalf("candidates %d %v", n, e)
	}
	rows, e := mem.List(ctx, "ws", memory.ListFilter{Limit: 100})
	if e != nil || len(rows) != 5 {
		t.Fatal(rows, e)
	}
	foreign, latest := false, false
	for _, m := range rows {
		if m.Title == "foreign learning" {
			foreign = m.Scope == memory.Workspace && m.WorkspaceID == "ws"
		}
		if m.Body == "Latest version recap" {
			latest = true
		}
		if m.Title == "inactive" || m.Body == "Old version body" || m.Body == "Old summary should not be ingested" {
			t.Fatal("wrong source selection", m)
		}
	}
	if !foreign || latest {
		t.Fatal("source global learning or slim version behavior changed", rows)
	}
	n, e = facade.IngestStory(ctx, o.Repository, "ws", story.ID, "owner")
	if e != nil || n != 5 {
		t.Fatal("candidate count changed to insertion count", n, e)
	}
	if rows, e = mem.List(ctx, "ws", memory.ListFilter{Limit: 100}); e != nil || len(rows) != 5 {
		t.Fatal("source memory dedup bypassed", rows, e)
	}
}

func TestProductMemoryRecallUsesSourceBudgetFocusAndActualBorrowedRemoteProtocol(t *testing.T) {
	o, _ := runtimeFixture(t)
	ctx := context.Background()
	type received struct {
		Story  string  `json:"story_id"`
		Focus  *string `json:"focus"`
		Budget uint64  `json:"token_budget"`
	}
	calls := make(chan received, 1)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "POST" || req.URL.Path != "/api/v1/workspaces/ws/memory/recall" || req.Header.Get("Authorization") != "Bearer owned-product-token" {
			t.Errorf("request %s %s auth=%t", req.Method, req.URL.Path, req.Header.Get("Authorization") != "")
		}
		var body received
		if e := json.NewDecoder(req.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		calls <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"story_id":"s","sections":[],"token_estimate":0,"used":[]}`))
	}))
	defer h.Close()
	mem, e := memory.NewRemote(o.Store, h.URL, "owned-product-token")
	if e != nil {
		t.Fatal(e)
	}
	defer mem.Close()
	facade, e := NewProductMemory(mem)
	if e != nil {
		t.Fatal(e)
	}
	if !facade.UsesMemory(mem) || facade.UsesMemory(nil) {
		t.Fatal("borrowed memory identity lost")
	}
	if _, e = NewProductMemory(nil); e == nil {
		t.Fatal("nil service accepted")
	}
	focus := " decisions "
	got, e := facade.RecallBrief(ctx, "ws", "s", &focus)
	if e != nil || got.StoryID != "s" {
		t.Fatal(got, e)
	}
	request := <-calls
	if request.Story != "s" || request.Focus == nil || *request.Focus != focus || request.Budget != 4000 {
		t.Fatal(request)
	}
}
