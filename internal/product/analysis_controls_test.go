package product

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAnalysisControlPlanUsesLatestPlanInPlaceWithoutBudgetOrHistory(t *testing.T) {
	o, _, l, ws, s := privateLauncher(t)
	c := context.Background()
	u := identity.User{ID: "owner"}
	if e := l.SavePlan(c, u, ws.ID, s.ID, "none"); e == nil || !strings.Contains(e.Error(), "no plan version for story") {
		t.Fatal(e)
	}
	old, e := o.Repository.AddVersion(c, productrepo.NewVersion{StoryID: s.ID, Kind: "plan", Title: "Preserved", BodyMD: "old", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.AddVersion(c, productrepo.NewVersion{StoryID: s.ID, Kind: "suggested", Title: "Later other kind", BodyMD: "unrelated", CreatedBy: u.ID}); e != nil {
		t.Fatal(e)
	}
	if e = l.SavePlan(c, identity.User{ID: "stranger"}, ws.ID, s.ID, "forbidden"); e == nil {
		t.Fatal("role bypass")
	}
	if e = l.SavePlan(c, u, ws.ID, s.ID, "- [x] accepted"); e != nil {
		t.Fatal(e)
	}
	v, e := o.Repository.GetVersion(c, old.ID)
	if e != nil || v.Title != "Preserved" || v.BodyMD != "- [x] accepted" {
		t.Fatal(v, e)
	}
	rows, e := o.Repository.ListVersions(c, s.ID)
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	lenses := AnalysisLenses()
	if len(lenses) != 4 || lenses[0].Skill != "po-story-overview" || !lenses[2].DefaultOn || lenses[3].Skill != "grill" || lenses[3].DefaultOn {
		t.Fatal(lenses)
	}
	lenses[0].Label = "modified"
	if AnalysisLenses()[0].Label != "PO Overview" {
		t.Fatal("mutable catalog")
	}
}
func TestAnalysisControlRetryValidationAndClosedOwnerNeverStartsProvider(t *testing.T) {
	o, r, l, _, s := privateLauncher(t)
	c := context.Background()
	u := identity.User{ID: "owner"}
	a, e := o.Repository.CreateAnalysis(c, productrepo.NewAnalysis{StoryID: s.ID, Status: "done", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ name, status, want string }{{"Lens", "running", "stop the active"}, {"Lens", "waiting", "stop the active"}, {"Lens", "pending", "stop the active"}, {SummarizerNamePrefix + "claude", "error", "summarizer can't"}} {
		row, e := o.Repository.AddAnalysisAgent(c, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: tc.name, Status: tc.status})
		if e != nil {
			t.Fatal(e)
		}
		if e = l.RetryAnalysisAgent(c, u, a.ID, row.ID); e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Fatal(tc, e)
		}
	}
	row, e := o.Repository.AddAnalysisAgent(c, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: "Lens", Status: "error"})
	if e != nil {
		t.Fatal(e)
	}
	held, e := claimAgentAttempt(row.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = l.RetryAnalysisAgent(c, u, a.ID, row.ID); e == nil || !strings.Contains(e.Error(), "still running or stopping") {
		t.Fatal(e)
	}
	held.Close()
	if e = r.Close(c); e != nil {
		t.Fatal(e)
	}
	if e = l.RetryAnalysisAgent(c, u, a.ID, row.ID); e == nil || !strings.Contains(e.Error(), "product service is closing") {
		t.Fatal(e)
	}
	guard, e := claimAgentAttempt(row.ID)
	if e != nil {
		t.Fatal("failed admission leaked claim", e)
	}
	guard.Close()
	if o.Manager.LiveCount() != 0 {
		t.Fatal("provider started")
	}
}
func TestAnalysisControlStopSignalsThenDrainsBeforeTerminalWrite(t *testing.T) {
	o, r, l, _, s := privateLauncher(t)
	c := context.Background()
	u := identity.User{ID: "owner"}
	a, e := o.Repository.CreateAnalysis(c, productrepo.NewAnalysis{StoryID: s.ID, Status: "done", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	row, e := o.Repository.AddAnalysisAgent(c, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: "Lens", Status: "running"})
	if e != nil {
		t.Fatal(e)
	}
	held, e := claimAgentAttempt(row.ID)
	if e != nil {
		t.Fatal(e)
	}
	flag := r.options.Host.AgentCancels().Register(row.ID)
	defer flag.Close()
	done := make(chan error, 1)
	go func() { done <- l.StopAnalysisAgent(c, u, a.ID, row.ID) }()
	deadline := time.After(time.Second)
	for !flag.IsCancelled() {
		select {
		case <-deadline:
			t.Fatal("cancel not signalled")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	cur, e := o.Repository.GetAnalysisAgent(c, row.ID)
	if e != nil || cur.Status != "running" {
		t.Fatal("terminal write before drain", cur, e)
	}
	select {
	case e := <-done:
		t.Fatal("returned before drain", e)
	default:
	}
	held.Close()
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	cur, e = o.Repository.GetAnalysisAgent(c, row.ID)
	if e != nil || cur.Status != "error" || cur.Error == nil || *cur.Error != "stopped by user" || cur.FinishedAt == nil {
		t.Fatal(cur, e)
	}
	if e = l.StopAnalysisAgent(c, u, a.ID, row.ID); e != nil {
		t.Fatal("idempotent stop", e)
	}
	other, e := o.Repository.CreateAnalysis(c, productrepo.NewAnalysis{StoryID: s.ID, Status: "done", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	if e = l.StopAnalysisAgent(c, u, other.ID, row.ID); e == nil || !strings.Contains(e.Error(), "analysis agent "+row.ID) {
		t.Fatal("foreign analysis allowed", e)
	}
}

func TestAnalysisControlAcceptedRetryKeepsCapturedContextAndReleasesOwnerAfterFinalWrite(t *testing.T) {
	o, r, l, _, s := privateLauncher(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u := identity.User{ID: "owner"}
	a, e := o.Repository.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: s.ID, Status: "done", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	row, e := o.Repository.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: "Lens", Status: "error"})
	if e != nil {
		t.Fatal(e)
	}
	unsafeID := "../../unsafe-control"
	if _, e = o.Store.Writer.Exec(`UPDATE product_analysis_agents SET id=? WHERE id=?`, unsafeID, row.ID); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(r.options.TempDir, "otto-product-"+a.ID+"-context.md")
	original := []byte("captured analysis context remains unchanged\n")
	if e = os.WriteFile(path, original, 0600); e != nil {
		t.Fatal(e)
	}
	if e = l.RetryAnalysisAgent(ctx, u, a.ID, unsafeID); e != nil {
		t.Fatal(e)
	}
	cancel() // accepted work borrows credentials, not the disconnected request's cancellation.
	limit := time.After(time.Second)
	for {
		current, e := o.Repository.GetAnalysisAgent(context.Background(), unsafeID)
		if e != nil {
			t.Fatal(e)
		}
		if current.Error != nil && *current.Error == "retry: unsafe agent id" {
			if current.Status != "error" || current.FinishedAt == nil {
				t.Fatal(current)
			}
			break
		}
		select {
		case <-limit:
			t.Fatal("accepted retry did not settle", current)
		case <-time.After(time.Millisecond):
		}
	}
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(path); e != nil || !bytes.Equal(b, original) {
		t.Fatal("captured context changed", string(b), e)
	}
	guard, e := claimAgentAttempt(unsafeID)
	if e != nil {
		t.Fatal("final write retained stale owner", e)
	}
	guard.Close()
	if o.Manager.LiveCount() != 0 {
		t.Fatal("unsafe protocol path started provider")
	}
}

func TestAnalysisCatalogMatchesPinnedSourceFieldsAndOrder(t *testing.T) {
	const sourceJSON = `[{"skill":"po-story-overview","label":"PO Overview","description":"Product-owner read: value, clarity, scope, and acceptance-criteria completeness.","default_on":true},{"skill":"story-architecture-overview","label":"Architecture","description":"Map the story to the codebase: repos, integration points, data impact, technical risks.","default_on":true},{"skill":"story-clarifying-questions","label":"Clarifying Questions","description":"The fewest, sharpest questions that make the story unambiguous.","default_on":true},{"skill":"grill","label":"Grill","description":"Adversarial interrogation: scope holes, ambiguities, untestable criteria, hidden dependencies.","default_on":false}]`
	got, e := json.Marshal(AnalysisLenses())
	if e != nil || string(got) != sourceJSON {
		t.Fatal(string(got), e)
	}
}
