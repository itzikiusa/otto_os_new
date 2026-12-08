package proof

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/memory"
	"otto/internal/reporules"
	"otto/internal/state"
)

type LegacyOptions struct {
	Store  *state.Store
	Events *events.Bus
	Memory *memory.Service
}
type LegacyService struct {
	o        LegacyOptions
	repo     *Repository
	findings *findingsrepo.Repository
	timeline *findingsrepo.Events
	rules    *reporules.Repository
}

func NewLegacy(o LegacyOptions) (*LegacyService, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Events == nil || o.Memory == nil {
		return nil, errors.New("legacy proof export requires actual state, memory and events")
	}
	return &LegacyService{o: o, repo: NewRepository(o.Store), findings: findingsrepo.New(o.Store), timeline: findingsrepo.NewEvents(o.Store), rules: reporules.New(o.Store)}, nil
}
func (s *LegacyService) WorkspaceForReview(ctx context.Context, review string) (string, error) {
	var repo, workspace string
	if err := s.o.Store.Reader.QueryRowContext(ctx, `SELECT repo_id FROM pr_reviews WHERE id=?`, review).Scan(&repo); err != nil {
		return "", storageError("get review", err)
	}
	if err := s.o.Store.Reader.QueryRowContext(ctx, `SELECT workspace_id FROM repos WHERE id=?`, repo).Scan(&workspace); err != nil {
		return "", storageError("get repo", err)
	}
	return workspace, nil
}
func (s *LegacyService) Assemble(ctx context.Context, review, workspace string) (findingmodel.ReviewProofPack, error) {
	findings, err := s.findings.ListFullForReview(ctx, review)
	if err != nil {
		return findingmodel.ReviewProofPack{}, err
	}
	ids := make([]string, 0, len(findings))
	for _, f := range findings {
		ids = append(ids, f.ID)
	}
	timeline, err := s.timeline.ListForFindings(ctx, ids)
	if err != nil {
		timeline = nil
	}
	rules, err := s.rules.List(ctx, workspace)
	if err != nil {
		rules = []findingmodel.RepoRule{}
	}
	return BuildReviewProofPack(review, workspace, chronotime.Now().RFC3339(), findings, timeline, rules), nil
}
func BuildReviewProofPack(review, workspace, generated string, findings []findingmodel.Finding, timeline map[string][]findingmodel.FindingEvent, rules []findingmodel.RepoRule) findingmodel.ReviewProofPack {
	summary := findingmodel.ReviewProofPackSummary{ByStatus: map[string]uint64{}, BySeverity: map[string]uint64{}}
	entries := make([]findingmodel.ReviewProofPackEntry, 0, len(findings))
	for _, f := range findings {
		summary.Total++
		summary.ByStatus[string(f.Status)]++
		summary.BySeverity[string(f.Severity)]++
		switch f.Status {
		case findingmodel.StatusVerified:
			summary.Verified++
		case findingmodel.StatusFixed:
			summary.Fixed++
		case findingmodel.StatusOpen:
			summary.Open++
		}
		if f.LinkedCommit != nil && *f.LinkedCommit != "" {
			summary.WithCommit++
		}
		if f.LinkedTest != nil && *f.LinkedTest != "" {
			summary.WithTest++
		}
		history := timeline[f.ID]
		if history == nil {
			history = []findingmodel.FindingEvent{}
		}
		entries = append(entries, findingmodel.ReviewProofPackEntry{Finding: f, Events: history})
	}
	if rules == nil {
		rules = []findingmodel.RepoRule{}
	}
	return findingmodel.ReviewProofPack{ReviewID: review, WorkspaceID: workspace, GeneratedAt: generated, Summary: summary, Findings: entries, RepoRules: rules}
}
func ReviewFindingMemory(f findingmodel.Finding) memory.NewMemory {
	refs := []memory.MemoryRef{}
	if f.LinkedCommit != nil && *f.LinkedCommit != "" {
		refs = append(refs, memory.MemoryRef{Kind: "commit", Ref: *f.LinkedCommit})
	}
	if f.LinkedTest != nil && *f.LinkedTest != "" {
		refs = append(refs, memory.MemoryRef{Kind: "test", Ref: *f.LinkedTest})
	}
	tags := []string{string(f.Severity), "finding"}
	if f.Category != nil {
		tags = append(tags, *f.Category)
	}
	fix := ""
	if f.SuggestedFix != nil {
		fix = *f.SuggestedFix
	}
	return memory.NewMemory{Collection: "findings", RecordType: "note", Scope: memory.Workspace, StoryID: f.JiraKey, Kind: "finding", Title: f.Title, Body: fmt.Sprintf("%s\n\nEvidence:\n%s\n\nReasoning:\n%s\n\nFix:\n%s", f.Body, f.Evidence, f.AgentReasoningSummary, fix), Entities: []string{}, Tags: tags, SourceKind: "analysis", SourceRef: f.LinkedCommit, Refs: refs, Visibility: "shared"}
}
func (s *LegacyService) Export(ctx context.Context, review, workspace, by string, keep *uint32) (findingmodel.ReviewProofPackExport, error) {
	pack, err := s.Assemble(ctx, review, workspace)
	if err != nil {
		return findingmodel.ReviewProofPackExport{}, err
	}
	summary, err := json.Marshal(pack.Summary)
	if err != nil {
		summary = []byte("{}")
	}
	snapshot, err := s.repo.CreateReviewExport(ctx, review, workspace, "markdown", RenderLegacyMarkdown(pack), string(summary), by)
	if err != nil {
		return snapshot, err
	}
	if keep != nil && *keep > 0 {
		if _, err = s.repo.PruneReviewExports(ctx, review, *keep); err != nil {
			slog.Warn("review proof pack prune failed", "error", err)
		}
	}
	for _, entry := range pack.Findings {
		if entry.Finding.Status == findingmodel.StatusVerified {
			if _, err = s.o.Memory.Save(ctx, workspace, by, []memory.NewMemory{ReviewFindingMemory(entry.Finding)}); err != nil {
				slog.Warn("proof-pack memory ingest failed", "error", err)
			}
		}
	}
	_, _ = s.o.Events.Publish(events.ProofPackExported{WorkspaceID: workspace, ReviewID: review, ProofPackID: snapshot.ID})
	return snapshot, nil
}

// UsesStore prevents a host from mixing export data with another role database.
func (s *LegacyService) UsesStore(store *state.Store) bool { return s.o.Store == store }
