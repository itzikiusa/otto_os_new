package daemon

import (
	"context"
	"net/http"
	"otto/internal/improve"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

type productApprovalPeer struct {
	prompts chan string
	release chan struct{}
}

func (p *productApprovalPeer) Produce(ctx context.Context, prompt, cwd, provider string) (improve.Proposal, error) {
	p.prompts <- prompt
	select {
	case <-p.release:
	case <-ctx.Done():
		return improve.Proposal{}, ctx.Err()
	}
	return improve.Proposal{RunSummary: "review"}, nil
}
func TestProductHostAnalysisControlsUseSelectedJobsAndImprovementOwner(t *testing.T) {
	f, o := privateProductHost(t)
	c := context.Background()
	p := &productApprovalPeer{make(chan string, 1), make(chan struct{})}
	defer close(p.release)
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: f.store, Events: f.bus, Home: o.Home, LibraryRoot: t.TempDir(), Producer: p})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := improve.NewEngine(c, improve.EngineOptions{Feedback: feedback})
	if e != nil {
		t.Fatal(e)
	}
	defer engine.Close(c)
	o.Improvement = engine
	r, e := composeProduct(c, f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(c)
	h := dispatchProduct(http.NotFoundHandler(), r)
	s, e := o.Repository.CreateStory(c, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "Actual Controls", Stage: "draft", TreeKind: "story", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + s.WorkspaceID + "/product/"
	if w := usageHostRequest(h, "GET", base+"lenses", "", f.token); w.Code != 200 || !strings.Contains(w.Body.String(), `"skill":"grill"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	v, e := o.Repository.AddVersion(c, productrepo.NewVersion{StoryID: s.ID, Kind: "plan", Title: "Preserve", BodyMD: "old", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	if w := usageHostRequest(h, "POST", base+"stories/"+s.ID+"/plan", `{"body_md":"toggled"}`, f.token); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if v, e = o.Repository.GetVersion(c, v.ID); e != nil || v.BodyMD != "toggled" || v.Title != "Preserve" {
		t.Fatal(v, e)
	}
	a, e := o.Repository.CreateAnalysis(c, productrepo.NewAnalysis{StoryID: s.ID, Status: "done", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	agent, e := o.Repository.AddAnalysisAgent(c, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: "Lens", Status: "running"})
	if e != nil {
		t.Fatal(e)
	}
	agentURL := "/api/v1/product/analyses/" + a.ID + "/agents/" + agent.ID
	if w := usageHostRequest(h, "POST", agentURL+"/retry", "", f.token); w.Code != 409 || !strings.Contains(w.Body.String(), "stop the active") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := usageHostRequest(h, "POST", agentURL+"/stop", "", f.token); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	run, e := o.Repository.CreateTestcaseRun(c, s.ID, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.AddTestcase(c, productrepo.NewTestcase{RunID: run.ID, StoryID: s.ID, Title: "actual case", Category: "edge", Priority: "high", StepsJSON: "[]"}); e != nil {
		t.Fatal(e)
	}
	if w := usageHostRequest(h, "POST", "/api/v1/product/testcase-runs/"+run.ID+"/approve", "", f.token); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"approved"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = r.Close(c); e != nil {
		t.Fatal(e)
	}
	if w := usageHostRequest(h, "POST", agentURL+"/stop", "", f.token); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if o.Manager.LiveCount() != 0 {
		t.Fatal("private control invoked provider")
	}
}
