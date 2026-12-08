package runwithotto

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"sync"

	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/serdejson"
)

var publicationClaims = struct {
	sync.Mutex
	ids map[string]bool
}{ids: map[string]bool{}}

func claimPublication(id string) (func(), bool) {
	publicationClaims.Lock()
	defer publicationClaims.Unlock()
	if publicationClaims.ids[id] {
		return nil, false
	}
	publicationClaims.ids[id] = true
	return func() { publicationClaims.Lock(); delete(publicationClaims.ids, id); publicationClaims.Unlock() }, true
}
func (s *Service) OpenPR(ctx context.Context, id string) (PRSummary, error) {
	ctx, done, err := s.admit(ctx)
	if err != nil {
		return PRSummary{}, err
	}
	defer done()
	release, ok := claimPublication(id)
	if !ok {
		return PRSummary{}, core.Error{Kind: core.Conflict, Detail: "a pull request for this run is already being opened"}
	}
	defer release()
	run, err := s.repo.Get(ctx, id)
	if err != nil {
		return PRSummary{}, err
	}
	if run.PRURL != nil && strings.TrimSpace(*run.PRURL) != "" {
		return PRSummary{}, core.Error{Kind: core.Conflict, Detail: "a pull request was already opened for this run: " + *run.PRURL}
	}
	var status *string
	if run.ProofPackID != nil {
		pack, err := s.o.Proof.Repository().GetPack(ctx, *run.ProofPackID)
		if err != nil {
			var problem core.Error
			if !errors.As(err, &problem) || problem.Kind != core.NotFound {
				return PRSummary{}, err
			}
		} else if pack.WorkspaceID == run.WorkspaceID && pack.WorkItemID == run.ID && pack.WorkItemKind == proof.WorkItemTask {
			if err = s.o.Proof.Repository().SetRepoLink(ctx, pack.ID, run.RepoID, nil); err != nil {
				return PRSummary{}, err
			}
			pack, err = s.o.Proof.RecomputeAndEmit(ctx, pack.ID)
			if err != nil {
				return PRSummary{}, err
			}
			live := string(pack.Status)
			status = &live
		}
	}
	if block := OpenPRBlockReason(run.ApprovalDecision, status, run.PRDraftJSON != nil, run.RepoID != nil); block != "" {
		kind := core.Invalid
		if block == ProofNotPassed {
			kind = core.Conflict
		}
		return PRSummary{}, core.Error{Kind: kind, Detail: string(block)}
	}
	revision, branch, err := s.checkProofRevision(ctx, run)
	if err != nil {
		return PRSummary{}, err
	}
	draft, err := decodeDraft(*run.PRDraftJSON)
	if err != nil {
		return PRSummary{}, err
	}
	if draft.SourceBranch != branch {
		return PRSummary{}, core.Error{Kind: core.Conflict, Detail: "PR source branch differs from the proven run branch — regenerate the draft"}
	}
	repo, err := s.gitHost.GetRepo(ctx, *run.RepoID)
	if err != nil {
		return PRSummary{}, err
	}
	if run.WorktreePath != nil {
		if err = s.gitHost.PushRevision(ctx, *run.WorktreePath, revision, branch, repo); err != nil {
			return PRSummary{}, err
		}
	}
	draft.ProofPackID = run.ProofPackID
	pr, err := s.gitHost.CreatePR(ctx, repo, draft)
	if err != nil {
		return pr, err
	}
	if err = s.repo.SetFields(ctx, id, Patch{PRURL: &pr.URL}); err != nil {
		return pr, err
	}
	stage := string(run.Status)
	_, _ = s.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "note", Status: &stage, Message: "PR opened: " + pr.URL})
	return pr, nil
}
func decodeDraft(raw string) (CreatePRRequest, error) {
	schema := serdejson.Schema{Name: "DraftPrResp", Fields: []serdejson.Field{{Name: "title", Kind: serdejson.String, Required: true}, {Name: "description", Kind: serdejson.String, Required: true}, {Name: "source_branch", Kind: serdejson.String, Required: true}, {Name: "target_branch", Kind: serdejson.String, Required: true}, {Name: "session_id", Kind: serdejson.String, Nullable: true, Default: true}}}
	fields, problem := serdejson.Parse([]byte(raw), schema)
	var draft CreatePRRequest
	if problem != nil {
		return draft, core.Error{Kind: core.Internal, Detail: "bad draft: " + problem.Plain()}
	}
	// Ignore unknown source fields; callers cannot set CreatePrReq's governance
	// fields through a saved DraftPrResp.
	_ = json.Unmarshal(fields["title"], &draft.Title)
	_ = json.Unmarshal(fields["description"], &draft.Description)
	_ = json.Unmarshal(fields["source_branch"], &draft.SourceBranch)
	_ = json.Unmarshal(fields["target_branch"], &draft.TargetBranch)
	return draft, nil
}
func runtimeFile(change FileChange) bool {
	return change.Kind == "untracked" && (change.Path == ".mcp.json" || change.Path == ".agents/mcp_config.json" || change.Path == ".grok/config.toml" || change.Path == ".env" || strings.HasPrefix(change.Path, ".env.") || path.Base(change.Path) == ".DS_Store")
}

const changedSinceProof = "run work changed since proof — commit the intended changes and assemble fresh proof before opening a PR"

func (s *Service) CheckProofRevision(ctx context.Context, run Run) (string, string, error) {
	ctx, done, err := s.admit(ctx)
	if err != nil {
		return "", "", err
	}
	defer done()
	return s.checkProofRevision(ctx, run)
}
func (s *Service) checkProofRevision(ctx context.Context, run Run) (string, string, error) {
	conflict := func() (string, string, error) {
		return "", "", core.Error{Kind: core.Conflict, Detail: changedSinceProof}
	}
	if run.WorktreePath == nil || run.ProofPackID == nil {
		return conflict()
	}
	status, err := s.gitHost.RepoStatus(ctx, *run.WorktreePath)
	if err != nil {
		return "", "", err
	}
	if status.Branch == "HEAD" || status.UntrackedTruncated || status.OpInProgress != nil || (run.Branch != nil && *run.Branch != status.Branch) {
		return conflict()
	}
	for _, change := range status.Changes {
		if !runtimeFile(change) {
			return conflict()
		}
	}
	head, err := s.gitHost.RevParse(ctx, *run.WorktreePath, "HEAD")
	if err != nil {
		return "", "", err
	}
	artifacts, err := s.o.Proof.Repository().ListArtifactsMeta(ctx, *run.ProofPackID)
	if err != nil {
		return "", "", err
	}
	for _, artifact := range artifacts {
		if artifact.Kind != proof.ArtifactDiff || artifact.Title != "Working tree diff" {
			continue
		}
		var value any
		switch metadata := artifact.Metadata.(type) {
		case *orderedjson.Object:
			value, _ = metadata.Get("head_commit")
		case map[string]any:
			value = metadata["head_commit"]
		}
		if commit, ok := value.(string); ok && commit == head {
			return head, status.Branch, nil
		}
	}
	return conflict()
}
