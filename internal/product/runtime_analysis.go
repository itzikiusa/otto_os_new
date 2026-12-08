package product

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"log/slog"
	"os"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/keyedlocks"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"time"
)

type lensDone struct {
	Name, Provider, FindingsJSON string
	Findings                     Findings
}

func lensSummaries(done []agentrun.IndexedResult[lensDone]) string {
	values := []string{}
	for _, d := range done {
		if d.Value.Findings.Summary != "" {
			values = append(values, d.Value.Findings.Summary)
		}
	}
	joined := strings.Join(values, " | ")
	if joined == "" {
		return "(no agent summaries available)"
	}
	return joined
}
func mergeLensFindings(done []agentrun.IndexedResult[lensDone]) SummaryFindings {
	v := SummaryFindings{Summary: lensSummaries(done), Questions: []FoundQuestion{}, SuggestedLearnings: []FoundLearning{}}
	for _, d := range done {
		v.Questions = append(v.Questions, d.Value.Findings.OpenQuestions...)
		v.SuggestedLearnings = append(v.SuggestedLearnings, d.Value.Findings.SuggestedLearnings...)
	}
	return v
}

// Persist independent source writes in order: questions, inactive suggestions,
// analysis status, UI notification, story stage, and timeline event. Individual
// SQL failures do not turn this sequence into a transaction or suppress peers.
func (r *Runtime) persistAnalysis(ctx context.Context, workspace string, story productrepo.ProductStory, analysis string, lensCount int, partial bool, outcome agentrun.FanoutOutcome[lensDone, SummaryFindings]) {
	summary := outcome.Summary.Value
	count := r.createAnalysisQuestions(ctx, story, analysis, summary)
	r.createAnalysisLearnings(ctx, story, summary)
	finalSummary := summary.Summary
	if strings.TrimSpace(finalSummary) == "" {
		finalSummary = lensSummaries(outcome.Reviewers)
	}
	status := "done"
	if partial {
		status = "partial"
	}
	repo := r.options.Service.repo
	if e := repo.SetAnalysisStatus(ctx, analysis, status, &finalSummary, true); e != nil {
		slog.Warn("product analysis status", "error", e)
	}
	_, _ = r.options.Host.options.Events.Publish(events.ProductChanged{WorkspaceID: workspace, StoryID: story.ID, Section: "analysis", Status: status})
	stage := "analyzed"
	if _, e := repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{Stage: &stage}); e != nil {
		slog.Warn("product analysis stage", "error", e)
	}
	if _, e := repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "analysis", Kind: "analyzed", Summary: fmt.Sprintf("analysis completed: %d lens agent(s), %d new question(s)", lensCount, count)}); e != nil {
		slog.Warn("product analysis event", "error", e)
	}
}
func (r *Runtime) createAnalysisQuestions(ctx context.Context, story productrepo.ProductStory, analysis string, summary SummaryFindings) int {
	repo := r.options.Service.repo
	old, _ := repo.ListQuestions(ctx, story.ID)
	seen := map[string]bool{}
	for _, q := range old {
		seen[cases.Lower(language.Und).String(strings.TrimSpace(q.Text))] = true
	}
	count := 0
	for _, q := range summary.Questions {
		norm := cases.Lower(language.Und).String(strings.TrimSpace(q.Text))
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		_, e := repo.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, AnalysisID: &analysis, Text: q.Text, Rationale: q.Rationale, Category: q.Category, CreatedBy: story.CreatedBy})
		if e != nil {
			slog.Warn("product analysis question", "error", e)
		} else {
			count++
		}
	}
	return count
}
func (r *Runtime) createAnalysisLearnings(ctx context.Context, story productrepo.ProductStory, summary SummaryFindings) {
	repo := r.options.Service.repo
	for _, l := range summary.SuggestedLearnings {
		if strings.TrimSpace(l.Title) == "" {
			continue
		}
		v, e := repo.CreateLearning(ctx, productrepo.NewLearning{WorkspaceID: story.WorkspaceID, Kind: l.Kind, Title: l.Title, Body: l.Body, Tags: "", RefsJSON: "[]", SourceStoryID: &story.ID, CreatedBy: story.CreatedBy})
		if e != nil {
			slog.Warn("product analysis learning", "error", e)
			continue
		}
		active := false
		if _, e = repo.UpdateLearning(ctx, v.ID, productrepo.LearningPatch{Active: &active}); e != nil {
			slog.Warn("product analysis deactivate learning", "error", e)
		}
	}
}

// AgentSpec retains one distinct lens/provider/model turn; neither duplicate
// lenses nor duplicate providers are collapsed by analysis orchestration.
type AgentSpec struct {
	Name, Skill, Provider string
	Model                 *string
}
type AnalysisRequest struct {
	Workspace                   workspaces.Workspace
	UserID, StoryID, AnalysisID string
	Specs                       []AgentSpec
	SummarizerProvider, CWD     string
	Focus                       *string
}

const SummarizerNamePrefix = "Summarizer · "
const summarizerStopped = "the summarizer was stopped"

func (r *Runtime) RunAnalysis(ctx context.Context, req AnalysisRequest) error {
	_, e := completeStudio(ctx, r.tasks, func(work context.Context) (struct{}, error) { r.runAnalysis(work, req); return struct{}{}, nil })
	return e
}
func (r *Runtime) runAnalysis(ctx context.Context, req AnalysisRequest) {
	repo := r.options.Service.repo
	story, e := repo.GetStory(ctx, req.StoryID)
	if e != nil {
		reason := "failed to load story"
		_ = repo.SetAnalysisStatus(ctx, req.AnalysisID, "error", &reason, true)
		return
	}
	path := filepath.Join(r.options.TempDir, "otto-product-"+req.AnalysisID+"-context.md")
	if e := os.WriteFile(path, []byte(r.storyContextMD(ctx, req.StoryID, story.Title, req.Focus)), 0644); e != nil {
		slog.Warn("product analysis context", "error", e)
	}
	seen := map[string]bool{}
	providers := []string{}
	for _, s := range req.Specs {
		providers = append(providers, s.Provider)
	}
	providers = append(providers, req.SummarizerProvider)
	for _, p := range providers {
		if !seen[p] {
			seen[p] = true
			if e := r.trust.Ensure(p, req.CWD); e != nil {
				slog.Warn("product analysis trust", "error", e)
			}
		}
	}
	cancel := r.options.Host.AgentCancels().Register(StoryRunCancelKey(req.StoryID))
	defer cancel.Close()
	reviewers := make([]agentrun.Reviewer[lensDone], 0, len(req.Specs))
	for i, spec := range req.Specs {
		cwd := SessionCWD(req.CWD, r.options.TempDir)
		reviewers = append(reviewers, func(work context.Context) (lensDone, error) { return r.runAnalysisLens(work, req, path, i, spec, cwd) })
	}
	summary := analysisSummarizer{runtime: r, request: req, title: story.Title}
	defer summary.close()
	out := agentrun.RunFanoutUntil(ctx, reviewers, 0, cancel.IsCancelled, summary.run, mergeLensFindings, func(slot agentrun.Slot, state agentrun.SlotState) { summary.onState(ctx, slot, state) })
	if out == nil {
		return
	}
	r.persistAnalysis(ctx, req.Workspace.ID, story, req.AnalysisID, len(req.Specs), len(out.Reviewers) < len(req.Specs), *out)
}
func findingsJSON(f Findings) string {
	// Source json! object is canonical key-sorted and emits empty vectors as [].
	questions := make([]any, 0, len(f.OpenQuestions))
	for _, q := range f.OpenQuestions {
		questions = append(questions, map[string]any{"text": q.Text, "rationale": q.Rationale, "category": q.Category})
	}
	learnings := make([]any, 0, len(f.SuggestedLearnings))
	for _, l := range f.SuggestedLearnings {
		learnings = append(learnings, map[string]any{"kind": l.Kind, "title": l.Title, "body": l.Body})
	}
	v := map[string]any{"summary": f.Summary, "related_repos": nonNil(f.RelatedRepos), "functionalities": nonNil(f.Functionalities), "integration_points": nonNil(f.IntegrationPoints), "risks": nonNil(f.Risks), "open_questions": questions, "suggested_learnings": learnings}
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		return ""
	}
	return string(raw)
}
func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
func (r *Runtime) runAnalysisLens(ctx context.Context, req AnalysisRequest, contextPath string, index int, spec AgentSpec, cwd string) (lensDone, error) {
	repo := r.options.Service.repo
	model := ""
	if spec.Model != nil {
		model = *spec.Model
	}
	row, e := repo.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: req.AnalysisID, Name: spec.Name + " · " + spec.Provider, Skill: spec.Skill, Provider: spec.Provider, Model: model, Status: "running"})
	if e != nil {
		return lensDone{}, fmt.Errorf("could not create the agent row: %v", e)
	}
	owner, e := drainAgentAttempt(ctx, row.ID)
	if e != nil {
		return lensDone{}, e
	}
	defer owner.Close()
	current, e := repo.GetAnalysisAgent(ctx, row.ID)
	if e != nil || current.Status != "running" {
		return lensDone{}, errors.New("stopped before it started")
	}
	path := filepath.Join(r.options.TempDir, fmt.Sprintf("otto-product-%s-%d.json", req.AnalysisID, index))
	prompt := AugmentWithOutPath(BuildAnalysisPrompt(r.skillBody(spec.Skill), contextPath, nil), path)
	result := r.options.Host.RunAgentWithRecovery(ctx, req.Workspace, req.UserID, LensRequest{Provider: spec.Provider, Model: spec.Model, Work: storyWork(req.StoryID), CWD: cwd, Prompt: prompt, OutPath: path, Timeout: 600 * time.Second, AgentID: &row.ID, Appearance: AnalysisAppearance(spec.Provider)})
	if result.SessionID != nil {
		_ = repo.SetAgentSession(ctx, row.ID, *result.SessionID)
	}
	return r.finishAnalysisLens(ctx, row.ID, spec, result)
}
func (r *Runtime) finishAnalysisLens(ctx context.Context, id string, spec AgentSpec, result LensRunResult) (lensDone, error) {
	repo := r.options.Service.repo
	if !result.Errored && result.Raw != nil {
		if f, ok := extractFindings(*result.Raw); ok {
			raw := findingsJSON(f)
			_ = repo.SetAgentStatus(ctx, id, "done", &raw, nil, true)
			return lensDone{Name: spec.Name, Provider: spec.Provider, FindingsJSON: raw, Findings: f}, nil
		}
	}
	if result.Reason != nil && *result.Reason == "superseded" {
		return lensDone{}, errors.New("superseded")
	}
	stopped := result.Reason != nil && *result.Reason == "stopped"
	var problem string
	if result.Errored {
		switch {
		case stopped:
			problem = "stopped by user"
		case result.Reason != nil:
			problem = fmt.Sprintf("agent failed after %d attempts (%s)", MaxAgentAttempts, *result.Reason)
		default:
			problem = "session produced no output (timeout/exit/start failure)"
		}
	} else {
		n := 0
		if result.Raw != nil {
			n = len(*result.Raw)
		}
		problem = fmt.Sprintf("could not parse Findings JSON from agent output (len=%d)", n)
	}
	_ = repo.SetAgentStatus(ctx, id, "error", nil, &problem, true)
	if !stopped {
		_, _ = r.options.Host.options.Events.Publish(events.Notice{Level: "warn", Title: "Analysis agent failed: " + spec.Name + " · " + spec.Provider, Body: problem})
	}
	return lensDone{}, errors.New(problem)
}

type analysisSummarizer struct {
	runtime *Runtime
	request AnalysisRequest
	title   string
	row     *string
	owner   *keyedlocks.Guard[string]
	reply   *string
}

func (s *analysisSummarizer) close() {
	if s.owner != nil {
		s.owner.Close()
	}
}
func (s *analysisSummarizer) onState(ctx context.Context, slot agentrun.Slot, state agentrun.SlotState) {
	if slot.Kind != agentrun.SummarizerSlot {
		return
	}
	repo := s.runtime.options.Service.repo
	switch state.Kind {
	case agentrun.SlotRunning:
		row, e := repo.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: s.request.AnalysisID, Name: SummarizerNamePrefix + s.request.SummarizerProvider, Skill: "po-story-overview", Provider: s.request.SummarizerProvider, Model: "", Status: "running"})
		if e == nil {
			owner, e := drainAgentAttempt(ctx, row.ID)
			if e == nil {
				s.row = &row.ID
				s.owner = owner
			}
		}
	case agentrun.SlotDone:
		if s.row != nil {
			_ = repo.SetAgentStatus(ctx, *s.row, "done", s.reply, nil, true)
			s.reply = nil
		}
	case agentrun.SlotFailed:
		if s.row != nil && state.Error != nil && state.Error.Error() != summarizerStopped {
			problem := state.Error.Error()
			_ = repo.SetAgentStatus(ctx, *s.row, "error", nil, &problem, true)
		}
	}
}
func (s *analysisSummarizer) run(ctx context.Context, done []agentrun.IndexedResult[lensDone]) (SummaryFindings, error) {
	r := s.runtime
	req := s.request
	repo := r.options.Service.repo
	if s.row != nil {
		row, e := repo.GetAnalysisAgent(ctx, *s.row)
		if e != nil || row.Status != "running" {
			return SummaryFindings{}, errors.New(summarizerStopped)
		}
	}
	if len(done) == 0 {
		return SummaryFindings{}, errors.New("no successful lens outputs to consolidate")
	}
	lenses := make([]LensFindings, 0, len(done))
	for _, d := range done {
		lenses = append(lenses, LensFindings{Name: d.Value.Name, Provider: d.Value.Provider, FindingsJSON: d.Value.FindingsJSON})
	}
	path := filepath.Join(r.options.TempDir, "otto-product-"+req.AnalysisID+"-summary.json")
	prompt := AugmentWithOutPath(BuildSummarizerPrompt(r.skillBody("po-story-overview"), s.title, lenses), path)
	result := r.options.Host.RunAgentWithRecovery(ctx, req.Workspace, req.UserID, LensRequest{Provider: req.SummarizerProvider, Work: storyWork(req.StoryID), CWD: SessionCWD(req.CWD, r.options.TempDir), Prompt: prompt, OutPath: path, Timeout: 600 * time.Second, AgentID: s.row, Appearance: AnalysisAppearance(req.SummarizerProvider)})
	if s.row != nil && result.SessionID != nil {
		_ = repo.SetAgentSession(ctx, *s.row, *result.SessionID)
	}
	// Source deliberately parses a raw summarizer reply without checking Errored.
	if result.Raw != nil {
		if parsed, ok := parseSummaryFindings(*result.Raw); ok {
			s.reply = result.Raw
			return parsed, nil
		}
	}
	return SummaryFindings{}, errors.New("summarizer produced no parseable JSON")
}
