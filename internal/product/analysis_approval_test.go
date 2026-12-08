package product

import (
	"context"
	"errors"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/productrepo"
	"strings"
	"testing"
	"time"
)

type approvalProducer struct {
	entered chan string
	release chan struct{}
}

func (p *approvalProducer) Produce(ctx context.Context, prompt, cwd, provider string) (improve.Proposal, error) {
	p.entered <- prompt
	<-p.release
	return improve.Proposal{RunSummary: "learned"}, nil
}
func TestAnalysisApprovalPersistsThenHandsActualNarrativeToJoinedEngine(t *testing.T) {
	o, r, l, _, s := privateLauncher(t)
	c := context.Background()
	u := identity.User{ID: "owner"}
	p := &approvalProducer{make(chan string, 1), make(chan struct{})}
	defer func() {
		select {
		case <-p.release:
		default:
			close(p.release)
		}
	}()
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: o.Store, Events: o.Events, Home: r.options.Home, LibraryRoot: t.TempDir(), Producer: p})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := improve.NewEngine(c, improve.EngineOptions{Feedback: feedback})
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		select {
		case <-p.release:
		default:
			close(p.release)
		}
		_ = r.Close(c)
		_ = engine.Close(c)
	}()
	run, e := o.Repository.CreateTestcaseRun(c, s.ID, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	tc, e := o.Repository.AddTestcase(c, productrepo.NewTestcase{RunID: run.ID, StoryID: s.ID, Title: "Keep exact case", Category: "edge", Priority: "high", StepsJSON: "[]"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = l.ApproveTestcaseRun(c, identity.User{ID: "stranger"}, run.ID, engine); e == nil {
		t.Fatal("role bypass")
	}
	current, e := o.Repository.GetTestcase(c, tc.ID)
	if e != nil || current.Status != "draft" {
		t.Fatal(current, e)
	}
	got, e := l.ApproveTestcaseRun(c, u, run.ID, engine)
	if e != nil || got.Status != "approved" {
		t.Fatal(got, e)
	}
	var prompt string
	select {
	case prompt = <-p.entered:
	case <-time.After(time.Second):
		t.Fatal("real engine producer did not receive narrative")
	}
	if !strings.Contains(prompt, "Keep exact case") || !strings.Contains(prompt, "story-test-cases") {
		t.Fatal(prompt)
	}
	current, e = o.Repository.GetTestcase(c, tc.ID)
	if e != nil || current.Status != "approved" {
		t.Fatal(current, e)
	}
	var trigger string
	if e = o.Store.Reader.QueryRow(`SELECT trigger FROM improvement_runs WHERE workspace_id=?`, s.WorkspaceID).Scan(&trigger); e != nil || trigger != "manual" {
		t.Fatal(trigger, e)
	}
	deadline, cancel := context.WithTimeout(c, 10*time.Millisecond)
	defer cancel()
	if e = r.Close(deadline); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("lost blocked accepted worker", e)
	}
	close(p.release)
	if e = r.Close(c); e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.GetTestcaseRun(c, run.ID); e != nil {
		t.Fatal("closed borrowed store", e)
	}
}
