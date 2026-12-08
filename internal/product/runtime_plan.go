package product

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type PlanRequest struct {
	Workspace          workspaces.Workspace
	UserID, StoryID    string
	Providers          []string
	SummarizerProvider string
	Interactive        bool
	Model              *string
	CWD                string
	Focus              *string
}

func (r *Runtime) RunGeneratePlan(ctx context.Context, req PlanRequest) error {
	_, e := completeStudio(ctx, r.tasks, func(work context.Context) (struct{}, error) { r.runGeneratePlan(work, req); return struct{}{}, nil })
	return e
}
func parsePlan(raw *string) *string {
	if raw == nil {
		return nil
	}
	value, ok := extractPlanFindings(*raw)
	if !ok || strings.TrimSpace(value.PlanMarkdown) == "" {
		return nil
	}
	return &value.PlanMarkdown
}

type planSessions struct {
	mu               sync.Mutex
	bus              *events.Bus
	workspace, story string
	interactive      bool
	ids              []string
}

func newPlanSessions(bus *events.Bus, workspace, story string, interactive bool) *planSessions {
	return &planSessions{bus: bus, workspace: workspace, story: story, interactive: interactive, ids: []string{}}
}
func (s *planSessions) record(id string) {
	s.mu.Lock()
	exists := false
	for _, old := range s.ids {
		if old == id {
			exists = true
			break
		}
	}
	if !exists {
		s.ids = append(s.ids, id)
	}
	ids := append([]string{}, s.ids...)
	s.mu.Unlock()
	_, _ = s.bus.Publish(events.PlanRun{WorkspaceID: s.workspace, StoryID: s.story, Interactive: s.interactive, SessionIDs: events.List[string](ids)})
}
func (r *Runtime) runGeneratePlan(ctx context.Context, req PlanRequest) {
	providers := []string{}
	for _, provider := range req.Providers {
		if strings.TrimSpace(provider) != "" {
			providers = append(providers, provider)
		}
	}
	if len(providers) == 0 {
		slog.Warn("product plan no providers resolved")
		return
	}
	story, e := r.options.Service.repo.GetStory(ctx, req.StoryID)
	if e != nil {
		slog.Warn("product plan get story", "error", e)
		return
	}
	skill := r.skillBody("story-task-breakdown")
	id := core.NewID()
	contextPath := filepath.Join(r.options.TempDir, "otto-product-plan-"+id+"-context.md")
	md := r.storyContextMD(ctx, req.StoryID, story.Title, req.Focus)
	md = r.appendAnswersAndSummary(ctx, req.StoryID, md)
	md = r.appendApprovedTests(ctx, req.StoryID, md)
	if e := os.WriteFile(contextPath, []byte(md), 0644); e != nil {
		slog.Warn("product plan context write", "error", e)
	}
	seen := map[string]bool{}
	for _, provider := range append(append([]string{}, providers...), req.SummarizerProvider) {
		if seen[provider] {
			continue
		}
		seen[provider] = true
		if e := r.trust.Ensure(provider, req.CWD); e != nil {
			slog.Warn("product plan trust", "error", e)
		}
	}
	runCancel := r.options.Host.AgentCancels().Register(StoryRunCancelKey(req.StoryID))
	defer runCancel.Close()
	sessions := newPlanSessions(r.options.Host.options.Events, req.Workspace.ID, req.StoryID, req.Interactive)
	run := func(work context.Context, provider, title, cwd, prompt, outPath string) *string {
		if !req.Interactive {
			prompt = PlanAutonomyDirective + prompt
		}
		result := r.options.Host.RunAgentWithRecovery(work, req.Workspace, req.UserID, LensRequest{Provider: provider, Model: req.Model, Work: storyWork(req.StoryID), CWD: cwd, Prompt: prompt, OutPath: outPath, Timeout: 300 * time.Second, Appearance: SessionAppearance{Title: title, Source: "product-plan"}, OnSession: sessions.record})
		return result.Raw
	}
	reviewers := make([]agentrun.Reviewer[PlanCandidate], 0, len(providers))
	for i, provider := range providers {
		outPath := filepath.Join(r.options.TempDir, fmt.Sprintf("otto-product-plan-%s-%d.json", id, i))
		prompt := AugmentWithOutPath(BuildPlanPrompt(skill, contextPath), outPath)
		cwd := SessionCWD(req.CWD, r.options.TempDir)
		reviewers = append(reviewers, func(work context.Context) (PlanCandidate, error) {
			value := parsePlan(run(work, provider, "Plan: "+provider, cwd, prompt, outPath))
			if value == nil {
				return PlanCandidate{}, errors.New("the planner produced no usable plan")
			}
			return PlanCandidate{Provider: provider, PlanMarkdown: *value}, nil
		})
	}
	summarize := func(work context.Context, done []agentrun.IndexedResult[PlanCandidate]) (*string, error) {
		candidates := make([]PlanCandidate, 0, len(done))
		for _, candidate := range done {
			candidates = append(candidates, candidate.Value)
		}
		outPath := filepath.Join(r.options.TempDir, "otto-product-plan-"+id+"-summary.json")
		prompt := AugmentWithOutPath(BuildPlanSummarizerPrompt(skill, story.Title, contextPath, candidates), outPath)
		value := parsePlan(run(work, req.SummarizerProvider, "Plan summarizer: "+req.SummarizerProvider, SessionCWD(req.CWD, r.options.TempDir), prompt, outPath))
		if value == nil {
			return nil, errors.New("the plan summarizer produced no usable plan")
		}
		return value, nil
	}
	fallback := func(done []agentrun.IndexedResult[PlanCandidate]) *string {
		if len(done) == 0 {
			return nil
		}
		value := done[0].Value.PlanMarkdown
		return &value
	}
	outcome := agentrun.RunFanoutUntil(ctx, reviewers, 2, runCancel.IsCancelled, summarize, fallback, nil)
	if outcome == nil {
		return
	}
	if outcome.Summary.Error != nil {
		slog.Warn("product plan summary keeping first candidate", "error", outcome.Summary.Error)
	}
	r.persistPlan(ctx, req.Workspace.ID, story, outcome.Summary.Value)
}
func (r *Runtime) appendApprovedTests(ctx context.Context, story, md string) string {
	runs, _ := r.options.Service.repo.ListTestcaseRuns(ctx, story)
	if len(runs) == 0 {
		return md
	}
	cases, _ := r.options.Service.repo.ListTestcases(ctx, runs[0].ID)
	first := true
	for _, testcase := range cases {
		if testcase.Status != "approved" {
			continue
		}
		if first {
			md += "\n## Approved Test Cases\n\n"
			first = false
		}
		md += fmt.Sprintf("### %s (%s, %s)\n", testcase.Title, testcase.Category, testcase.Priority)
		if value, e := orderedjson.Decode([]byte(testcase.StepsJSON)); e == nil {
			if obj, ok := value.(*orderedjson.Object); ok {
				if raw, _ := obj.Get("preconditions"); raw != nil {
					if rows, ok := raw.([]any); ok && len(rows) > 0 {
						md += "**Preconditions:**\n"
						for _, v := range rows {
							if s, ok := v.(string); ok {
								md += "- " + s + "\n"
							}
						}
					}
				}
				if raw, _ := obj.Get("steps"); raw != nil {
					if rows, ok := raw.([]any); ok && len(rows) > 0 {
						md += "**Steps:**\n"
						for i, v := range rows {
							if s, ok := v.(string); ok {
								md += fmt.Sprintf("%d. %s\n", i+1, s)
							}
						}
					}
				}
				if raw, _ := obj.Get("expected"); raw != nil {
					if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
						md += "**Expected:** " + s + "\n"
					}
				}
			}
		}
		md += "\n"
	}
	return md
}
func (r *Runtime) persistPlan(ctx context.Context, workspace string, story productrepo.ProductStory, plan *string) {
	status := "error"
	if plan != nil {
		if _, e := r.options.Service.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "plan", Title: "Implementation Plan", BodyMD: *plan, CreatedBy: story.CreatedBy}); e != nil {
			slog.Warn("product plan add version", "error", e)
		}
		stage := "planned"
		if _, e := r.options.Service.repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{Stage: &stage}); e != nil {
			slog.Warn("product plan stage", "error", e)
		}
		if _, e := r.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "plan", Kind: "plan_generated", Summary: "Implementation plan generated"}); e != nil {
			slog.Warn("product plan event", "error", e)
		}
		status = "done"
	} else {
		reason := "plan generation produced no usable plan (all planning agents failed or returned unparseable/empty output)"
		slog.Warn("product plan failed", "reason", reason)
		_, _ = r.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "plan", Kind: "plan_error", Summary: reason})
	}
	_, _ = r.options.Host.options.Events.Publish(events.ProductChanged{WorkspaceID: workspace, StoryID: story.ID, Section: "plan", Status: status})
}
