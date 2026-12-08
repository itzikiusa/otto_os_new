package review

import (
	"context"
	"fmt"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/prdraft"
	"otto/internal/settings"
	"otto/internal/skillinline"
	"otto/internal/textutil"
	"strings"
	"time"
)

type DraftPRRequest struct {
	Base string  `json:"base"`
	Head *string `json:"head,omitempty"`
}
type DraftPRResponse struct {
	Title        string  `json:"title"`
	Description  string  `json:"description"`
	SourceBranch string  `json:"source_branch"`
	TargetBranch string  `json:"target_branch"`
	SessionID    *string `json:"session_id,omitempty"`
}
type DraftCommitResponse struct {
	Message    string  `json:"message"`
	FromStaged bool    `json:"from_staged"`
	SessionID  *string `json:"session_id"`
}

func ParseCommitDraft(text string) string {
	trimmed := trim(text)
	if rest, ok := strings.CutPrefix(trimmed, "```"); ok {
		if end := strings.LastIndex(rest, "```"); end >= 0 {
			inner := rest[:end]
			if _, body, ok := strings.Cut(inner, "\n"); ok {
				return trim(body)
			}
			return trim(inner)
		}
	}
	return trimmed
}
func CommitDraftPrompt(diff string, staged bool, branch, skill string) string {
	truncated := ""
	if len(diff) > 40_000 {
		truncated = "(diff truncated for brevity)\n\n"
		diff = textutil.ClipBytesOnCharBoundary(diff, 40_000)
	}
	scope := "the working-tree changes (nothing is staged yet)"
	if staged {
		scope = "the STAGED changes (what is about to be committed)"
	}
	jira := ""
	if key := prdraft.JiraKeyFromBranch(branch); key != "" {
		jira = fmt.Sprintf("This change is for Jira issue %s. Prefix the subject line with `%s` (e.g. `%s type(scope): summary`); do NOT repeat the key in the body. ", key, key, key)
	}
	base := fmt.Sprintf("You are writing a git commit message for %s. Based ONLY on the diff below, write:\n- a Conventional Commits subject line: `type(scope): summary` (type ∈ feat, fix, docs, style, refactor, perf, test, build, ci, chore; scope optional; imperative mood; ≤72 chars; no trailing period)\n- an optional body (blank line, then a short bullet list of WHAT changed and WHY) when the change is non-trivial; omit the body for tiny changes.\nInfer and honor any repo convention you can see in the diff (e.g. an emoji prefix or a scope naming style). %sReply with ONLY the raw commit message text — no prose, no explanation, and no markdown code fence.\n\n%sDIFF:\n%s", scope, jira, truncated, diff)
	return prdraft.ComposePrompt(skill, base)
}
func (r *Runtime) draftModel(ctx context.Context) string {
	raw, _ := r.o.Settings.Get(ctx, settings.PRDraftModelKey)
	return settings.PRDraftModelFrom(raw)
}
func (r *Runtime) draftContext(ctx context.Context) (context.Context, func(), error) {
	if e := r.admit(); e != nil {
		return nil, nil, e
	}
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	return owned, func() { stop(); cancel(); r.tasks.Done() }, nil
}
func (r *Runtime) DraftPR(ctx context.Context, user identity.User, repo RepoRef, req DraftPRRequest) (DraftPRResponse, error) {
	return r.draftPRCore(ctx, user, repo, req, nil)
}

// DraftPRForRun stamps source ownership before the actual managed turn. It is
// an internal API; ordinary HTTP requests cannot supply a run association.
func (r *Runtime) DraftPRForRun(ctx context.Context, user identity.User, repo RepoRef, req DraftPRRequest, runID string) (DraftPRResponse, error) {
	return r.draftPRCore(ctx, user, repo, req, &runID)
}

func (r *Runtime) draftPRCore(ctx context.Context, user identity.User, repo RepoRef, req DraftPRRequest, forRun *string) (DraftPRResponse, error) {
	ctx, release, e := r.draftContext(ctx)
	if e != nil {
		return DraftPRResponse{}, e
	}
	defer release()
	ws, e := r.o.Workspaces.Get(ctx, repo.WorkspaceID)
	if e != nil {
		return DraftPRResponse{}, e
	}
	var base, head *string
	if trim(req.Base) != "" {
		base = &req.Base
	}
	if req.Head != nil {
		v := trim(*req.Head)
		if v != "" {
			head = &v
		}
	}
	reader, closeReader, e := r.gitHost.OpenPRDraftReader(repo.Path)
	if e != nil {
		return DraftPRResponse{}, e
	}
	if closeReader != nil {
		defer closeReader()
	}
	inline, e := skillinline.New(r.o.Library, r.o.Home)
	if e != nil {
		return DraftPRResponse{}, e
	}
	prompt, e := prdraft.BuildForRepo(ctx, reader, base, head, inline)
	if e != nil {
		return DraftPRResponse{}, e
	}
	raw, e := r.draftMetaForRun(ctx, "pr-draft", forRun)
	if e != nil {
		return DraftPRResponse{}, e
	}
	result, e := r.o.Runs.RunSessionTurn(ctx, ws, user, agentrun.TurnRequest{Title: "PR draft · " + prompt.SourceBranch, CWD: repo.Path, Provider: "claude", Meta: raw, Prompt: prompt.Text, StuckAfter: 300 * time.Second})
	if e != nil {
		return DraftPRResponse{}, e
	}
	title, description := prdraft.ParsePRDraft(result.Reply, prompt.SourceBranch)
	if key := prdraft.JiraKeyFromBranch(prompt.SourceBranch); key != "" {
		title = prdraft.EnsureJiraInSubject(title, key)
	}
	return DraftPRResponse{Title: title, Description: description, SourceBranch: prompt.SourceBranch, TargetBranch: prompt.TargetBranch, SessionID: &result.SessionID}, nil
}
func (r *Runtime) DraftCommit(ctx context.Context, user identity.User, repo RepoRef) (DraftCommitResponse, error) {
	ctx, release, e := r.draftContext(ctx)
	if e != nil {
		return DraftCommitResponse{}, e
	}
	defer release()
	diff, _, e := r.gitHost.StagedDiffTextCapped(ctx, repo.Path, 80_000)
	if e != nil {
		return DraftCommitResponse{}, e
	}
	staged := true
	if trim(diff) == "" {
		diff, _, e = r.gitHost.DiffTextCapped(ctx, repo.Path, nil, 80_000)
		if e != nil {
			return DraftCommitResponse{}, e
		}
		staged = false
	}
	if trim(diff) == "" {
		return DraftCommitResponse{}, core.Error{Kind: core.Invalid, Detail: "nothing to commit — no staged or unstaged changes"}
	}
	branch, _ := r.gitHost.CurrentBranch(ctx, repo.Path)
	inline, e := skillinline.New(r.o.Library, r.o.Home)
	if e != nil {
		return DraftCommitResponse{}, e
	}
	prompt := CommitDraftPrompt(diff, staged, branch, inline.Resolve("commit-message"))
	ws, e := r.o.Workspaces.Get(ctx, repo.WorkspaceID)
	if e != nil {
		return DraftCommitResponse{}, e
	}
	raw, e := r.draftMeta(ctx, "commit-draft")
	if e != nil {
		return DraftCommitResponse{}, e
	}
	name := branch
	if trim(name) == "" {
		name = "HEAD"
	}
	result, e := r.o.Runs.RunSessionTurn(ctx, ws, user, agentrun.TurnRequest{Title: "Commit draft · " + name, CWD: repo.Path, Provider: "claude", Meta: raw, Prompt: prompt, StuckAfter: 300 * time.Second})
	if e != nil {
		return DraftCommitResponse{}, e
	}
	message := ParseCommitDraft(result.Reply)
	if key := prdraft.JiraKeyFromBranch(branch); key != "" {
		message = prdraft.EnsureJiraInCommit(message, key)
	}
	return DraftCommitResponse{Message: message, FromStaged: staged, SessionID: &result.SessionID}, nil
}

func (r *Runtime) draftMeta(ctx context.Context, source string) ([]byte, error) {
	return r.draftMetaForRun(ctx, source, nil)
}
func (r *Runtime) draftMetaForRun(ctx context.Context, source string, forRun *string) ([]byte, error) {
	m := orderedjson.New()
	m.Set("source", source)
	m.Set("model", r.draftModel(ctx))
	m.Set("lean_turn", true)
	if forRun != nil {
		m.Set("run_id", *forRun)
	}
	return orderedjson.Marshal(m)
}
