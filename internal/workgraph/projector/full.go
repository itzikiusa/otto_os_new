package projector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"otto/internal/automation"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/review"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"otto/internal/usage"
	"otto/internal/workflows"
	"otto/internal/workgraph"
	"otto/internal/workspaces"
)

// Options contains actual authoritative readers, never optional successful
// callbacks. Usage is borrowed and consulted only by explicit refresh methods.
type Options struct {
	Store            *state.Store
	Service          *workgraph.Service
	Events           *events.Bus
	Workflows        *workflows.Store
	Reviews          *review.Repository
	Products         *productrepo.Repository
	Swarms           *swarmrepo.Repository
	Usage            *usage.Engine
	ReconcileSeconds *uint64
}
type Projector struct {
	*SessionProjector
	o     Options
	goals *automation.GoalLoopsRepo
}

// New starts the source live receiver, off-startup full backfill and optional
// source safety timer. Root must first authorize the selected profile lifecycle.
func New(parent context.Context, o Options) (*Projector, error) {
	p, e := newProjector(parent, o)
	if e != nil {
		return nil, e
	}
	live := liveState{}
	p.startWith(p.backfillAll, func(ctx context.Context, event events.Event) { p.handleSourceEvent(ctx, &live, event) })
	return p, nil
}
func newProjector(parent context.Context, o Options) (*Projector, error) {
	if parent == nil || !o.Service.DependenciesMatch(o.Store, o.Events) || o.Workflows == nil || !o.Workflows.UsesStore(o.Store) || o.Reviews == nil || !o.Reviews.UsesStore(o.Store) || o.Products == nil || !o.Products.UsesStore(o.Store) || o.Swarms == nil || !o.Swarms.UsesStore(o.Store) || o.Usage == nil {
		return nil, errors.New("workgraph projector requires actual same-state service, source repositories, events, usage and lifetime")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	sessions, e := newSessions(parent, o.Service, sessionsrepo.New(o.Store), workspaces.New(o.Store), o.Events, SessionOptions{ReconcileSeconds: o.ReconcileSeconds})
	if e != nil {
		return nil, e
	}
	return &Projector{SessionProjector: sessions, o: o, goals: automation.NewGoalLoopsRepo(o.Store)}, nil
}
func (p *Projector) handleSourceEvent(ctx context.Context, live *liveState, event events.Event) {
	switch e := event.(type) {
	case events.SwarmRunUpdated:
		value, err := orderedjson.Decode(e.Run)
		if err != nil {
			return
		}
		if obj, ok := value.(*orderedjson.Object); ok {
			if id, ok := obj.Get("project_id"); ok {
				if id, ok := id.(string); ok {
					p.upsertSwarm(ctx, id)
				}
			}
		}
	case events.SwarmTaskUpdated:
		p.upsertSwarm(ctx, e.ProjectID)
	case events.SwarmStatus:
		if projects, err := p.o.Swarms.ListProjects(ctx, e.SwarmID); err == nil {
			for _, project := range projects {
				p.upsertSwarm(ctx, project.ID)
			}
		}
	case events.GoalLoopUpdated:
		p.upsertGoal(ctx, e.LoopID)
	case events.WorkflowRunUpdated:
		if runStatusChanged(live, e.RunID, e.Status) {
			p.upsertWorkflow(ctx, e.RunID, &e.NodesTotal)
		}
	case events.ReviewChanged:
		p.upsertReview(ctx, e.WorkspaceID, e.ReviewID)
	case events.ProductChanged:
		p.upsertProduct(ctx, e.StoryID)
	case events.PlanRun:
		p.upsertProduct(ctx, e.StoryID)
	default:
		p.handleEvent(ctx, event)
	}
}
func (p *Projector) upsertSwarm(ctx context.Context, id string) {
	project, e := p.o.Swarms.GetProject(ctx, id)
	if e != nil {
		return
	}
	var cost float64
	var total *float64
	if e = p.o.Store.Reader.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_usd),0.0) FROM swarm_runs WHERE project_id=?`, id).Scan(&cost); e == nil {
		total = &cost
	}
	_, _ = p.service.Record(ctx, swarmUpsert(project, total))
}
func (p *Projector) addArtifact(ctx context.Context, a workgraph.NewArtifact) {
	present, _ := p.service.Repo().HasArtifact(ctx, a.WorkItemID, a.Kind, a.Reference)
	if !present {
		_, _ = p.service.AddArtifact(ctx, a)
	}
}
func rawObject(entries ...orderedjson.Entry) json.RawMessage {
	obj := orderedjson.New()
	for _, entry := range entries {
		obj.Set(entry.Key, entry.Value)
	}
	b, _ := orderedjson.Marshal(obj)
	return b
}
func (p *Projector) upsertGoal(ctx context.Context, id string) {
	g, e := p.goals.Get(ctx, id)
	if e != nil {
		return
	}
	item, e := p.service.Record(ctx, goalUpsert(g))
	if e != nil {
		return
	}
	if g.Branch != nil {
		p.addArtifact(ctx, workgraph.NewArtifact{WorkItemID: item.ID, WorkspaceID: g.WorkspaceID, Kind: workgraph.ArtifactLink, Title: "Branch " + *g.Branch, Reference: cloned(g.WorktreePath), Payload: rawObject(orderedjson.Entry{Key: "branch", Value: *g.Branch}, orderedjson.Entry{Key: "worktree", Value: g.WorktreePath})})
	}
}
func (p *Projector) upsertWorkflow(ctx context.Context, id string, nodes *uint32) {
	run, e := p.o.Workflows.RunHead(ctx, id, nodes == nil)
	if e != nil || run == nil {
		return
	}
	_, _ = p.service.Record(ctx, workflowUpsert(*run, nodes))
}
func (p *Projector) upsertProduct(ctx context.Context, id string) {
	story, e := p.o.Products.GetStory(ctx, id)
	if e == nil {
		p.upsertProductRow(ctx, story)
	}
}
func (p *Projector) upsertProductRow(ctx context.Context, s productrepo.ProductStory) {
	_, _ = p.service.Record(ctx, productUpsert(s))
}
func (p *Projector) upsertReview(ctx context.Context, workspace, id string) {
	r, e := p.o.Reviews.ReviewHead(ctx, id)
	if e == nil {
		p.upsertReviewRow(ctx, workspace, r)
	}
}
func (p *Projector) upsertReviewRow(ctx context.Context, workspace string, r review.Review) {
	var label *string
	_ = p.o.Store.Reader.QueryRowContext(ctx, `SELECT name FROM repos WHERE id=?`, r.RepoID).Scan(&label)
	item, e := p.service.Record(ctx, reviewUpsert(workspace, r, label))
	if e != nil {
		return
	}
	if r.SummaryMD != nil || r.Verdict != nil {
		p.addArtifact(ctx, workgraph.NewArtifact{WorkItemID: item.ID, WorkspaceID: workspace, Kind: workgraph.ArtifactReport, Title: "Review verdict", Reference: owned(r.ID), Payload: rawObject(orderedjson.Entry{Key: "verdict", Value: r.Verdict}, orderedjson.Entry{Key: "blocker_count", Value: r.BlockerCount}, orderedjson.Entry{Key: "summary_md", Value: r.SummaryMD})})
	}
	up := reviewPRUpsert(workspace, r, label)
	if up == nil {
		return
	}
	pr, e := p.service.Record(ctx, *up)
	if e != nil {
		return
	}
	_, _ = p.service.AddEdge(ctx, workspace, item.ID, pr.ID, workgraph.RelationReviews)
	p.addArtifact(ctx, workgraph.NewArtifact{WorkItemID: pr.ID, WorkspaceID: workspace, Kind: workgraph.ArtifactPR, Title: fmt.Sprintf("PR #%d", r.PRNumber), Reference: owned(up.SourceID), Payload: rawObject(orderedjson.Entry{Key: "repo_id", Value: r.RepoID}, orderedjson.Entry{Key: "pr_number", Value: r.PRNumber})})
}
func (p *Projector) backfillAll(ctx context.Context) {
	spaces, e := p.workspaces.ListAll(ctx)
	if e != nil {
		return
	}
	stories, _ := p.o.Products.ListStories(ctx)
	for _, space := range spaces {
		if ctx.Err() != nil {
			return
		}
		p.backfillWorkspace(ctx, space.ID, stories)
	}
}
func (p *Projector) backfillWorkspace(ctx context.Context, workspace string, stories []productrepo.ProductStory) {
	p.reconcileSessions(ctx, workspace)
	if swarms, e := p.o.Swarms.ListSwarms(ctx, workspace); e == nil {
		for _, swarm := range swarms {
			if projects, e := p.o.Swarms.ListProjects(ctx, swarm.ID); e == nil {
				for _, project := range projects {
					p.upsertSwarm(ctx, project.ID)
				}
			}
		}
	}
	if goals, e := p.goals.ListByWorkspace(ctx, workspace); e == nil {
		for _, g := range goals {
			p.upsertGoal(ctx, g.ID)
		}
	}
	if definitions, e := p.o.Workflows.List(ctx, workspace); e == nil {
		for _, definition := range definitions {
			if ids, e := p.o.Workflows.RecentRunIDs(ctx, definition.ID, 5); e == nil {
				for _, id := range ids {
					p.upsertWorkflow(ctx, id, nil)
				}
			}
		}
	}
	if reviews, e := p.o.Reviews.RecentHeadsInWorkspace(ctx, workspace, 50); e == nil {
		for _, r := range reviews {
			p.upsertReviewRow(ctx, workspace, r)
		}
	}
	for _, story := range stories {
		if story.WorkspaceID == workspace {
			p.upsertProductRow(ctx, story)
		}
	}
}
func closedProjector() error {
	return core.Error{Kind: core.Conflict, Detail: "workgraph projector is shutting down"}
}
func (p *Projector) BackfillWorkspace(caller context.Context, workspace string) error {
	ctx, done, ok := p.admit(caller)
	if !ok {
		return closedProjector()
	}
	defer done()
	stories, _ := p.o.Products.ListStories(ctx)
	p.backfillWorkspace(ctx, workspace, stories)
	return ctx.Err()
}
func (p *Projector) BackfillAll(caller context.Context) error {
	ctx, done, ok := p.admit(caller)
	if !ok {
		return closedProjector()
	}
	defer done()
	p.backfillAll(ctx)
	return ctx.Err()
}

const sourceFloatEpsilon = 0x1p-52

func singleCostChanged(old, cost float64) bool {
	return cost > 0 && math.Abs(cost-old) > sourceFloatEpsilon
}
func batchCostChanged(old, cost float64) bool {
	return !math.IsInf(cost, 0) && !math.IsNaN(cost) && cost >= 0 && math.Abs(cost-old) > sourceFloatEpsilon
}
func (p *Projector) RefreshItemCost(caller context.Context, workspace string, item workgraph.WorkItem) error {
	ctx, done, ok := p.admit(caller)
	if !ok {
		return closedProjector()
	}
	defer done()
	if item.Kind != workgraph.KindSession && item.Kind != workgraph.KindExternalTrigger {
		return ctx.Err()
	}
	if total := p.o.Usage.SessionTotalsFor(ctx, item.SourceID, nil); total != nil && singleCostChanged(item.CostSoFar, total.CostUSD) {
		_ = p.service.SetCost(ctx, workspace, item.ID, total.CostUSD)
	}
	return ctx.Err()
}
func (p *Projector) RefreshSessionCosts(caller context.Context, workspace string) error {
	ctx, done, ok := p.admit(caller)
	if !ok {
		return closedProjector()
	}
	defer done()
	items, _ := p.service.Repo().ListItems(ctx, workspace, workgraph.MissionFilter{Limit: owned(int64(500))})
	ids := []string{}
	for _, item := range items {
		if item.Kind == workgraph.KindSession || item.Kind == workgraph.KindExternalTrigger {
			ids = append(ids, item.SourceID)
		}
	}
	totals, available := p.o.Usage.SessionTotalsForIDs(ctx, ids)
	if !available {
		return ctx.Err()
	}
	costs := make(map[string]float64, len(totals))
	for _, total := range totals {
		costs[total.SessionID] = total.CostUSD
	}
	for _, item := range items {
		if item.Kind != workgraph.KindSession && item.Kind != workgraph.KindExternalTrigger {
			continue
		}
		if cost, ok := costs[item.SourceID]; ok && batchCostChanged(item.CostSoFar, cost) {
			_ = p.service.SetCost(ctx, workspace, item.ID, cost)
		}
	}
	return ctx.Err()
}
