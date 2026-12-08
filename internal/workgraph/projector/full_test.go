package projector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/automation"
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/review"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"otto/internal/usage"
	"otto/internal/workflows"
	"otto/internal/workgraph"
	"strings"
	"testing"
	"time"
)

func fullFixture(t *testing.T) (*Projector, *state.Store, *trace) {
	t.Helper()
	base, store, _, probe := fixture(t)
	// This is the actual usage owner in an explicitly unavailable private setup.
	// No successful native query/total is substituted; source offline no-op is
	// checked separately and actual usage execution remains a root-only gate.
	engine := usage.StartEngine(context.Background(), usage.Config{Enabled: false}, t.TempDir(), usage.EngineOptions{Locate: func(*string) (string, error) { return "", errors.New("private usage disabled") }})
	t.Cleanup(func() { engine.Close() })
	p, e := newProjector(context.Background(), Options{Store: store, Service: base.service, Events: base.events, Workflows: workflows.NewStore(store), Reviews: review.NewRepository(store), Products: productrepo.New(store), Swarms: swarmrepo.New(store), Usage: engine, ReconcileSeconds: ptr(uint64(0))})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(p.Close)
	return p, store, probe
}
func fullExec(t *testing.T, s *state.Store, query string, args ...any) {
	t.Helper()
	if _, e := s.Writer.Exec(query, args...); e != nil {
		t.Fatal(e)
	}
}
func sourceParents(t *testing.T, p *Projector, s *state.Store) (automation.GoalLoop, workflows.Workflow, review.Review, productrepo.ProductStory) {
	t.Helper()
	ctx := context.Background()
	fullExec(t, s, `INSERT INTO swarms(id,workspace_id,name,created_by,created_at,updated_at) VALUES('sw','w','private swarm','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	fullExec(t, s, `INSERT INTO swarm_projects(id,swarm_id,workspace_id,name,created_by,created_at,updated_at) VALUES('project','sw','w','private project','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	fullExec(t, s, `INSERT INTO swarm_runs(id,swarm_id,workspace_id,project_id,agent_id,cost_usd,enqueued_at) VALUES('cost1','sw','w','project','agent',1.25,'2026-01-01T00:00:00Z'),('cost2','sw','w','project','agent',2.25,'2026-01-01T00:00:00Z')`)
	goal, e := automation.NewGoalLoopsRepo(s).Create(ctx, automation.NewGoalLoop{WorkspaceID: "w", Name: "private goal", RepoPath: "/private", CreatedBy: "u", Definition: automation.GoalLoopDefinition{Title: "private"}, Limits: automation.DefaultGoalLoopLimits(), Config: automation.DefaultGoalLoopConfig()})
	if e != nil {
		t.Fatal(e)
	}
	if e = automation.NewGoalLoopsRepo(s).SetBranch(ctx, goal.ID, "private/branch", "/private/tree", "private-base"); e != nil {
		t.Fatal(e)
	}
	workflow, e := p.o.Workflows.Create(ctx, "w", "private workflow", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "log", Kind: "log"}}, Edges: []workflows.Edge{}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	for i := range 6 {
		run, e := p.o.Workflows.CreateRun(ctx, workflow.ID, "w", json.RawMessage(`{}`), ptr("u"))
		if e != nil {
			t.Fatal(e)
		}
		fullExec(t, s, `UPDATE workflow_runs SET started_at=? WHERE id=?`, fmt.Sprintf("2026-01-01T00:00:%02dZ", i), run.ID)
	}
	fullExec(t, s, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','w','private repository','/private','2026-01-01T00:00:00Z')`)
	r, e := p.o.Reviews.CreateReview(ctx, "repo", 42)
	if e != nil {
		t.Fatal(e)
	}
	story, e := p.o.Products.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "w", SourceKind: "local", SourceKey: "private", Title: "private story", Stage: "closed", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	return goal, workflow, r, story
}
func TestWholeSourceBackfillActualParentsArtifactsEdgesCapsAndNoAuditAmplification(t *testing.T) {
	p, s, probe := fullFixture(t)
	goal, workflow, r, story := sourceParents(t, p, s)
	probe.take() // exclude actual fixture creation/GetReview comment reads
	ctx := context.Background()
	if e := p.BackfillWorkspace(ctx, "w"); e != nil {
		t.Fatal(e)
	}
	for _, key := range []workgraph.SourceKey{{Kind: workgraph.KindSwarm, SourceID: "project"}, {Kind: workgraph.KindGoalLoop, SourceID: goal.ID}, {Kind: workgraph.KindReview, SourceID: r.ID}, {Kind: workgraph.KindPR, SourceID: "repo:42"}, {Kind: workgraph.KindProductStory, SourceID: story.ID}} {
		item, e := p.service.Repo().FindBySource(ctx, "w", key.Kind, key.SourceID)
		if e != nil || item == nil {
			t.Fatal(key, item, e)
		}
		if key.Kind == workgraph.KindSwarm && item.CostSoFar != 3.5 {
			t.Fatal("actual run cost aggregate", item)
		}
	}
	items, e := p.service.Repo().ListItems(ctx, "w", workgraph.MissionFilter{Kind: ptr(workgraph.KindWorkflow)})
	if e != nil || len(items) != 5 {
		t.Fatal("source five recent run IDs", items, e)
	}
	goalItem, _ := p.service.Repo().FindBySource(ctx, "w", workgraph.KindGoalLoop, goal.ID)
	arts, e := p.service.Repo().ArtifactsFor(ctx, goalItem.ID)
	if e != nil || len(arts) != 1 || arts[0].Kind != workgraph.ArtifactLink || arts[0].Reference == nil || *arts[0].Reference != "/private/tree" {
		t.Fatal(arts, e)
	}
	prItem, _ := p.service.Repo().FindBySource(ctx, "w", workgraph.KindPR, "repo:42")
	arts, e = p.service.Repo().ArtifactsFor(ctx, prItem.ID)
	if e != nil || len(arts) != 1 || arts[0].Kind != workgraph.ArtifactPR {
		t.Fatal(arts, e)
	}
	var edges int
	if e = s.Reader.QueryRow(`SELECT COUNT(*) FROM work_edges WHERE from_item_id IN(SELECT id FROM work_items WHERE source_id=?) AND to_item_id=? AND relation='reviews'`, r.ID, prItem.ID).Scan(&edges); e != nil || edges != 1 {
		t.Fatal("actual item FK edge", edges, e)
	}
	var auditsBefore, auditsAfter int
	_ = s.Reader.QueryRow(`SELECT COUNT(*) FROM work_events`).Scan(&auditsBefore)
	if e = p.BackfillWorkspace(ctx, "w"); e != nil {
		t.Fatal(e)
	}
	_ = s.Reader.QueryRow(`SELECT COUNT(*) FROM work_events`).Scan(&auditsAfter)
	if auditsAfter != auditsBefore {
		t.Fatal("reconcile amplified audits", auditsBefore, auditsAfter)
	}
	for _, q := range probe.take() {
		if strings.Contains(q, "pr_review_comments") {
			t.Fatal("source head projection parsed comments", q)
		}
		if strings.Contains(q, "workflow_runs") && strings.Contains(q, "nodes_json") && !strings.Contains(q, "json_array_length") {
			t.Fatal("source parsed full run node payload", q)
		}
	}
	// Workflow-only backfill retains source counts from SQL, not execution.
	_ = workflow
}
func TestSourceLiveWorkflowProgressIsSQLiteOnlyAndUsesRealHead(t *testing.T) {
	p, s, probe := fullFixture(t)
	_, wf, _, _ := sourceParents(t, p, s)
	ctx := context.Background()
	runs, e := p.o.Workflows.RecentRunIDs(ctx, wf.ID, 1)
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
	fullExec(t, s, `UPDATE workflow_runs SET status='running',nodes_json='deliberately invalid' WHERE id=?`, runs[0])
	live := liveState{}
	probe.take()
	event := events.WorkflowRunUpdated{WorkspaceID: "w", RunID: runs[0], Status: "running", NodesTotal: 7}
	p.handleSourceEvent(ctx, &live, event)
	item, e := p.service.Repo().FindBySource(ctx, "w", workgraph.KindWorkflow, runs[0])
	if e != nil || item == nil || item.ContextSummary == nil || *item.ContextSummary != "Workflow run · 7 nodes" {
		t.Fatal(item, e)
	}
	probe.take()
	for range 100 {
		event.NodesTotal++
		p.handleSourceEvent(ctx, &live, event)
	}
	if q := probe.take(); len(q) != 0 {
		t.Fatal("source progress event reads", q)
	}
	fullExec(t, s, `UPDATE workflow_runs SET status='success' WHERE id=?`, runs[0])
	event.Status = "success"
	p.handleSourceEvent(ctx, &live, event)
	item, _ = p.service.Repo().FindBySource(ctx, "w", workgraph.KindWorkflow, runs[0])
	if item == nil || item.Status != workgraph.StatusSucceeded || len(live.runStatus) != 0 {
		t.Fatal(item, live.runStatus)
	}
}
func TestConcreteUsageOfflineNeverFabricatesCostAndCostPoliciesRemainDistinct(t *testing.T) {
	p, _, _ := fullFixture(t)
	ctx := context.Background()
	item, e := p.service.Record(ctx, workgraph.WorkItemUpsert{WorkspaceID: "w", Kind: workgraph.KindSession, SourceID: "private", Title: "private", Status: workgraph.StatusRunning, OwnerKind: workgraph.ActorUser, RiskLevel: workgraph.RiskLow, CostSoFar: ptr(3.5)})
	if e != nil {
		t.Fatal(e)
	}
	if e = p.RefreshItemCost(ctx, "w", item); e != nil {
		t.Fatal(e)
	}
	if e = p.RefreshSessionCosts(ctx, "w"); e != nil {
		t.Fatal(e)
	}
	item, e = p.service.Repo().GetItem(ctx, "w", item.ID)
	if e != nil || item.CostSoFar != 3.5 {
		t.Fatal("offline usage manufactured a total", item, e)
	}
	if !singleCostChanged(3.5, 4) || singleCostChanged(3.5, 0) || singleCostChanged(3.5, -1) || singleCostChanged(3.5, 3.5) {
		t.Fatal("source single cost >0")
	}
	if !batchCostChanged(3.5, 0) || batchCostChanged(3.5, -1) || batchCostChanged(3.5, 3.5) {
		t.Fatal("source batch finite/nonnegative")
	}
	p.Close()
	if e = p.BackfillWorkspace(ctx, "w"); e == nil {
		t.Fatal("closed whole source host claimed success")
	}
}

func TestWholeProjectorValidatesActualAuthorityAndOwnsPublishedEventLifecycle(t *testing.T) {
	p, s, _ := fullFixture(t)
	goal, _, r, story := sourceParents(t, p, s)
	ctx := context.Background()
	for _, missing := range []string{"store", "service", "events", "workflows", "reviews", "products", "swarms", "usage"} {
		o := p.o
		switch missing {
		case "store":
			o.Store = nil
		case "service":
			o.Service = nil
		case "events":
			o.Events = nil
		case "workflows":
			o.Workflows = nil
		case "reviews":
			o.Reviews = nil
		case "products":
			o.Products = nil
		case "swarms":
			o.Swarms = nil
		case "usage":
			o.Usage = nil
		}
		if q, e := newProjector(ctx, o); e == nil {
			q.Close()
			t.Fatal(missing)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if q, e := newProjector(canceled, p.o); e == nil {
		q.Close()
		t.Fatal("canceled lifetime")
	}
	other, e := state.Open(ctx, t.TempDir()+"/other.db")
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	for _, foreign := range []string{"service", "workflows", "reviews", "products", "swarms"} {
		o := p.o
		switch foreign {
		case "service":
			o.Service = workgraph.New(workgraph.NewRepo(other), o.Events)
		case "workflows":
			o.Workflows = workflows.NewStore(other)
		case "reviews":
			o.Reviews = review.NewRepository(other)
		case "products":
			o.Products = productrepo.New(other)
		case "swarms":
			o.Swarms = swarmrepo.New(other)
		}
		if q, e := newProjector(ctx, o); e == nil {
			q.Close()
			t.Fatal("foreign authority", foreign)
		}
	}
	live, e := New(ctx, p.o)
	if e != nil {
		t.Fatal(e)
	}
	defer live.Close()
	await := func(kind workgraph.WorkKind, id string, status workgraph.WorkStatus) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			item, e := p.service.Repo().FindBySource(ctx, "w", kind, id)
			if e == nil && item != nil && item.Status == status {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("actual event projection did not settle", kind, id, status)
	}
	await(workgraph.KindGoalLoop, goal.ID, workgraph.StatusPending)
	if e = automation.NewGoalLoopsRepo(s).UpdateRuntime(ctx, goal.ID, automation.GoalPaused, automation.PhaseDone, 1, 25); e != nil {
		t.Fatal(e)
	}
	_, _ = p.events.Publish(events.GoalLoopUpdated{WorkspaceID: "w", LoopID: goal.ID, Status: "paused"})
	await(workgraph.KindGoalLoop, goal.ID, workgraph.StatusWaiting)
	if _, e = p.o.Products.UpdateStory(ctx, story.ID, productrepo.StoryPatch{Stage: ptr("blocked")}); e != nil {
		t.Fatal(e)
	}
	_, _ = p.events.Publish(events.PlanRun{WorkspaceID: "w", StoryID: story.ID})
	await(workgraph.KindProductStory, story.ID, workgraph.StatusBlocked)
	fullExec(t, s, `UPDATE swarm_projects SET status='done' WHERE id='project'`)
	_, _ = p.events.Publish(events.SwarmRunUpdated{WorkspaceID: "w", SwarmID: "sw", Run: json.RawMessage(`{"project_id":"project"}`)})
	await(workgraph.KindSwarm, "project", workgraph.StatusSucceeded)
	if e = p.o.Reviews.SetStatus(ctx, r.ID, review.ReviewDone, nil); e != nil {
		t.Fatal(e)
	}
	_, _ = p.events.Publish(events.ReviewChanged{WorkspaceID: "w", ReviewID: r.ID, Status: "done"})
	await(workgraph.KindReview, r.ID, workgraph.StatusSucceeded)
	await(workgraph.KindPR, "repo:42", workgraph.StatusDone)
	live.Close()
	if e = automation.NewGoalLoopsRepo(s).UpdateRuntime(ctx, goal.ID, automation.GoalRunning, automation.PhasePlanning, 2, 35); e != nil {
		t.Fatal(e)
	}
	_, _ = p.events.Publish(events.GoalLoopUpdated{WorkspaceID: "w", LoopID: goal.ID, Status: "running"})
	item, e := p.service.Repo().FindBySource(ctx, "w", workgraph.KindGoalLoop, goal.ID)
	if e != nil || item == nil || item.Status != workgraph.StatusWaiting {
		t.Fatal("closed receiver wrote after join", item, e)
	}
	if e = s.Reader.PingContext(ctx); e != nil {
		t.Fatal("closed borrowed state", e)
	}
}
func TestWholeBackfillScopesWorkspaceAndLimitsReviewHeads(t *testing.T) {
	p, s, probe := fullFixture(t)
	_, _, _, _ = sourceParents(t, p, s)
	ctx := context.Background()
	for i := range 51 {
		r, e := p.o.Reviews.CreateReview(ctx, "repo", 0)
		if e != nil {
			t.Fatal(e)
		}
		fullExec(t, s, `UPDATE pr_reviews SET created_at=? WHERE id=?`, fmt.Sprintf("2026-02-01T00:%02d:00Z", i), r.ID)
	}
	fullExec(t, s, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('other','Other','/other','2026-01-01T00:00:00Z')`)
	other, e := p.o.Products.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "other", SourceKind: "local", SourceKey: "other", Title: "other", Stage: "closed", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	probe.take()
	if e = p.BackfillWorkspace(ctx, "w"); e != nil {
		t.Fatal(e)
	}
	items, e := p.service.Repo().ListItems(ctx, "w", workgraph.MissionFilter{Kind: ptr(workgraph.KindReview)})
	if e != nil || len(items) != 50 {
		t.Fatal("source50 recent heads", len(items), e)
	}
	if item, e := p.service.Repo().FindBySource(ctx, "other", workgraph.KindProductStory, other.ID); e != nil || item != nil {
		t.Fatal("single-workspace backfill projected foreign story", item, e)
	}
	queries := probe.take()
	heads := 0
	for _, q := range queries {
		if strings.Contains(q, "FROM pr_reviews") {
			heads++
		}
		if strings.Contains(q, "pr_review_comments") {
			t.Fatal("head backfill read comments", q)
		}
	}
	if heads != 1 {
		t.Fatal("source one recent head query", heads)
	}
	if e = p.BackfillAll(ctx); e != nil {
		t.Fatal(e)
	}
	if item, e := p.service.Repo().FindBySource(ctx, "other", workgraph.KindProductStory, other.ID); e != nil || item == nil {
		t.Fatal("whole authoritative workspace pass", item, e)
	}
}
func TestWholeProjectorCloseCancelsAndJoinsRealBootWriterWait(t *testing.T) {
	p, s, _ := fullFixture(t)
	sourceParents(t, p, s)
	s.Writer.SetMaxOpenConns(1)
	conn, e := s.Writer.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	before := s.Writer.Stats().WaitCount
	live, e := New(context.Background(), p.o)
	if e != nil {
		t.Fatal(e)
	}
	defer live.Close()
	deadline := time.Now().Add(time.Second)
	for s.Writer.Stats().WaitCount == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.Writer.Stats().WaitCount == before {
		conn.Close()
		t.Fatal("source boot did not reach real writer wait")
	}
	closed := make(chan struct{})
	go func() { live.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		conn.Close()
		t.Fatal("boot projection outlived cancellation/join")
	}
	if e = conn.Close(); e != nil {
		t.Fatal(e)
	}
	var items int
	if e = s.Reader.QueryRow(`SELECT COUNT(*) FROM work_items`).Scan(&items); e != nil || items != 0 {
		t.Fatal("canceled boot published late source work", items, e)
	}
}
