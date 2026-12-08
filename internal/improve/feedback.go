package improve

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"reflect"
	"strings"
	"unicode/utf8"
)

// ProposalProducer is the source's typed analysis-provider boundary. Production
// composition uses RealProposalProducer; fixture producers may return proposals.
type ProposalProducer interface {
	Produce(context.Context, string, string, string) (Proposal, error)
}
type FeedbackOptions struct {
	Store             *state.Store
	Events            *events.Bus
	Home, LibraryRoot string
	Producer          ProposalProducer
}

// FeedbackService borrows its dependencies and starts no background workers.
// Review owns each asynchronous call and joins those calls before closing them.
type FeedbackService struct {
	o          FeedbackOptions
	repo       repository
	workspaces *workspaces.Repo
}

func nilProducer(p ProposalProducer) bool {
	if p == nil {
		return true
	}
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

func NewFeedbackService(o FeedbackOptions) (*FeedbackService, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Events == nil || nilProducer(o.Producer) || o.Home == "" || o.LibraryRoot == "" || !filepath.IsAbs(o.Home) || !filepath.IsAbs(o.LibraryRoot) {
		return nil, fmt.Errorf("improve: actual store, events, producer, captured absolute home and library root are required")
	}
	return &FeedbackService{o: o, repo: repository{o.Store}, workspaces: workspaces.New(o.Store)}, nil
}
func cfgForWorkspace(w workspaces.Workspace) Config {
	raw, err := orderedjson.Marshal(w.Settings)
	if err != nil {
		return DefaultConfig()
	}
	return EffectiveConfig(raw)
}
func (s *FeedbackService) LearnReviewFeedback(ctx context.Context, workspace, comment, disposition, narrative string) (*string, error) {
	w, err := s.workspaces.Get(ctx, workspace)
	if err != nil {
		return nil, err
	}
	if !cfgForWorkspace(w).Enabled {
		return nil, nil
	}
	source := "review:" + comment + ":" + disposition
	claim, err := s.repo.claimEvidence(ctx, source)
	if err != nil || claim == nil {
		return nil, err
	}
	if s.repo.checkpointDone(claim.checkpoint) {
		return nil, s.repo.finishEvidence(ctx, source, claim.token, nil)
	}
	narrative = capChars(narrative, 12000)
	catalog := skillCatalog(w.RootPath, s.o.LibraryRoot)
	targets := []string{}
	CollectSkillMentions(narrative, &targets)
	for _, item := range catalog {
		if strings.Contains(narrative, item.Name) {
			addSkill(&targets, item.Name)
		}
	}
	if len(catalog) > 0 {
		narrative += "\n\nAvailable skills (read-only discovery; not an auto-apply allow-list):\n"
		for _, item := range catalog {
			narrative += fmt.Sprintf("- %s: %s\n", item.Name, item.Content)
		}
	}
	id, runErr := s.runForNarrative(ctx, workspace, "Review feedback: "+disposition, narrative, targets)
	var checkpoint *string
	if runErr == nil {
		if r, err := s.repo.getRun(ctx, id); err == nil && r.Status == "done" {
			value := `"done"`
			checkpoint = &value
		}
	}
	if err := s.repo.finishEvidence(ctx, source, claim.token, checkpoint); err != nil {
		return nil, err
	}
	if runErr != nil {
		return nil, runErr
	}
	return &id, nil
}
func (s *FeedbackService) publish(e events.Event) { _, _ = s.o.Events.Publish(e) }
func (s *FeedbackService) emitFinished(ws, id, status string, applied, pending int64) {
	s.publish(events.ImprovementRunFinished{WorkspaceID: ws, RunID: id, Status: status, Applied: applied, Pending: pending})
}
func (s *FeedbackService) runForNarrative(ctx context.Context, ws, title, text string, targets []string) (string, error) {
	r, err := s.repo.createRun(ctx, ws)
	if err != nil {
		return "", err
	}
	id, err := s.runNarrativeBody(ctx, r.ID, ws, title, text, targets)
	if err != nil {
		current, getErr := s.repo.getRun(ctx, r.ID)
		if getErr != nil || current.Status == "running" {
			detail := err.Error()
			if e := s.repo.finishRun(ctx, r.ID, "failed", "", 0, 0, 0, &detail); e == nil {
				s.emitFinished(ws, r.ID, "failed", 0, 0)
			}
		}
	}
	return id, err
}
func (s *FeedbackService) runNarrativeBody(ctx context.Context, id, ws, title, text string, targets []string) (string, error) {
	s.publish(events.ImprovementRunStarted{WorkspaceID: ws, RunID: id})
	w, err := s.workspaces.Get(ctx, ws)
	if err != nil {
		return "", err
	}
	cfg := cfgForWorkspace(w)
	prompt := buildPrompt(loadSkillInstructions(w.RootPath), w.Name, title, text, targets, cfg.SkillAllowlist, readCandidateSkills(w.RootPath, s.o.LibraryRoot, targets), readMemory(w.RootPath, s.o.Home))
	var edits []ProposedEdit
	var summaries, failures []string
	for _, provider := range EffectiveProviders(cfg.Providers) {
		p, err := s.o.Producer.Produce(ctx, prompt, w.RootPath, provider)
		if err != nil {
			slog.Warn("run_for_narrative: provider produced no proposal", "provider", provider, "error", err)
			failures = append(failures, provider+": "+err.Error())
			continue
		}
		for _, e := range p.Edits {
			if strings.TrimSpace(e.Rationale) == "" {
				e.Rationale = "[via " + provider + "]"
			} else {
				e.Rationale = "[via " + provider + "] " + e.Rationale
			}
			edits = append(edits, e)
		}
		if summary := strings.TrimSpace(p.RunSummary); summary != "" {
			summaries = append(summaries, "["+provider+"] "+summary)
		}
	}
	if len(edits) == 0 && len(summaries) == 0 && len(failures) > 0 {
		detail := strings.Join(failures, "; ")
		if err = s.repo.finishRun(ctx, id, "failed", "", 1, 0, 0, &detail); err != nil {
			return "", err
		}
		s.emitFinished(ws, id, "failed", 0, 0)
		return id, nil
	}
	applied, pending := s.processProposalEdits(ctx, w.RootPath, ws, id, edits, cfg)

	summary := strings.Join(summaries, "\n")
	if len(failures) > 0 {
		summary += "\n\n(skipped: " + strings.Join(failures, "; ") + ")"
	}
	if err = s.repo.finishRun(ctx, id, "done", summary, 1, applied, pending, nil); err != nil {
		return "", err
	}
	s.emitFinished(ws, id, "done", applied, pending)
	s.publish(events.ImprovementUpdated{Kind: "run_finished", ID: &id})
	return id, nil
}
func (s *FeedbackService) processEdit(ctx context.Context, root, ws, runID string, e ProposedEdit, cfg Config) (string, error) {
	path, err := resolveTarget(root, e.TargetType, e.TargetRef, s.o.LibraryRoot, s.o.Home)
	if err != nil {
		return "", err
	}
	var before *string
	if raw, err := os.ReadFile(path); err == nil && utf8.Valid(raw) {
		value := string(raw)
		before = &value
	}
	status := "pending"
	if Decide(e, cfg.SkillAllowlist, cfg.Autonomy) == Apply {
		if parent := transcript.ParentPath(path); parent != nil {
			if err = os.MkdirAll(*parent, 0777); err != nil {
				return "", internalError(fmt.Sprintf("create dir %s: %v", *parent, err))
			}
		}
		applied, err := safeAutoApply(path, e, before)
		if err != nil {
			return "", err
		}
		if applied {
			status = "applied"
		}
	}
	if err = s.repo.createEdit(ctx, ws, runID, path, status, e, before); err != nil {
		return "", err
	}
	return status, nil
}
