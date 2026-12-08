package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/events"
	"otto/internal/review"
	"otto/internal/state"
	"otto/internal/usage/budget"
	"strings"
)

// WorkflowReviewHost borrows the existing review runtime. Its repository is
// obtained from that runtime; no parallel review DAO or reviewer executor exists.
type WorkflowReviewHost struct {
	Runtime *review.Runtime
	Git     *WorkflowGitHost
	GitHost GitExecutionHost
	Budgets *budget.Service
	Home    string
}

func (h *WorkflowReviewHost) gitHost() GitExecutionHost {
	if h == nil {
		return nil
	}
	if !nilInterface(h.GitHost) {
		return h.GitHost
	}
	return h.Git.asGitExecutionHost()
}

func (h *WorkflowReviewHost) validate(db *state.Store, bus *events.Bus, checker BudgetChecker) error {
	gh := h.gitHost()
	if h == nil || h.Runtime == nil || gh == nil || h.Budgets == nil || h.Home == "" || !h.Runtime.UsesStore(db) || !h.Runtime.UsesEvents(bus) || !h.Budgets.UsesStore(db) || !gh.UsesStore(db) {
		return fmt.Errorf("workflow review host requires actual shared review runtime, Git, budgets, store, bus and captured home")
	}
	actual, ok := checker.(*budget.Service)
	if !ok || actual != h.Budgets {
		return fmt.Errorf("workflow review host requires the same actual budget service")
	}
	return gh.Validate()
}

type WorkflowReviewTarget struct {
	RepoID, Worktree string
	Base             *string
	Label            string
}

// PublishedWorkflowReviewTargets implements source priority before the final
// actual registered-repo/Git fallback. Handled distinguishes a required failure
// from an absent published target; an ambient repo_id never hides declarations.
func PublishedWorkflowReviewTargets(params, input json.RawMessage, declared []RepoEntry, home string) ([]WorkflowReviewTarget, []string, bool, error) {
	p, m := bindingFields(params), bindingFields(input)
	out := []WorkflowReviewTarget{}
	logs := []string{}
	nonblank := func(fields map[string]json.RawMessage, key string) bool {
		v, ok := stringSpec(fields, key)
		return ok && strings.TrimSpace(v) != ""
	}
	if nonblank(p, "repo_id") || nonblank(p, "worktree_path") {
		return out, logs, false, nil
	}
	var entries []json.RawMessage
	_ = json.Unmarshal(m["repos"], &entries)
	for _, entry := range entries {
		v := bindingFields(entry)
		rid, _ := stringSpec(v, "repo_id")
		wt, _ := stringSpec(v, "worktree")
		rid = strings.TrimSpace(rid)
		wt = strings.TrimSpace(wt)
		if rid == "" || wt == "" {
			continue
		}
		base := prBase(v, nil)
		wt = expandAgentTilde(wt, home)
		var live *string
		matchedRepo := false
		for _, d := range declared {
			if d.RepoID != nil && *d.RepoID == rid {
				matchedRepo = true
				live = d.Base
				break
			}
		}
		if !matchedRepo {
			for _, d := range declared {
				if d.Worktree != nil && *d.Worktree == wt {
					live = d.Base
					break
				}
			}
		}
		if live != nil && strings.TrimSpace(*live) != "" && (base == nil || *base != *live) {
			old := "unset"
			if base != nil {
				old = *base
			}
			logs = append(logs, fmt.Sprintf("review_run: base for %s taken from repos.json (%s), not the value threaded through the run input (%s)", rid, *live, old))
			copy := *live
			base = &copy
		}
		out = append(out, WorkflowReviewTarget{RepoID: rid, Worktree: wt, Base: base})
	}
	if len(out) > 0 {
		return out, logs, true, nil
	}
	if nonblank(m, "worktree") || nonblank(m, "worktree_path") {
		return out, logs, false, nil
	}
	if msg := AllDeclaredErrored(declared); msg != nil {
		return out, logs, true, invalid("review_run: no declared repos[] entry resolved — " + *msg)
	}
	for _, d := range declared {
		if d.Error == nil && d.RepoID != nil && d.Worktree != nil {
			out = append(out, WorkflowReviewTarget{RepoID: *d.RepoID, Worktree: *d.Worktree, Base: d.Base, Label: d.Repo})
		}
	}
	return out, logs, len(out) > 0, nil
}
func (h *WorkflowReviewHost) resolveTargets(ctx context.Context, workspace string, params, input json.RawMessage, files *RunContextFiles, runCWD string, runBase *string) ([]WorkflowReviewTarget, []string, error) {
	var declared []RepoEntry
	if files != nil {
		declared = files.Repos()
	}
	targets, logs, handled, e := PublishedWorkflowReviewTargets(params, input, declared, h.Home)
	if handled || e != nil {
		return targets, logs, e
	}
	p, m := bindingFields(params), bindingFields(input)
	id, _ := firstPRString(p, "repo_id")
	if _, ok := stringSpec(p, "repo_id"); !ok {
		id, _ = stringSpec(m, "repo_id")
	}
	gh := h.gitHost()
	if strings.TrimSpace(id) != "" {
		if gh == nil {
			return nil, logs, invalid("repo '" + id + "' is not a registered repo")
		}
		if _, e := gh.GetRepo(ctx, id); e != nil {
			return nil, logs, invalid("repo '" + id + "' is not a registered repo")
		}
	} else {
		hint, ok := stringSpec(p, "worktree_path")
		if !ok {
			hint, ok = stringSpec(m, "working_directory")
		}
		if !ok {
			hint = runCWD
		}
		if resolved := resolveWorkflowRepoPath(ctx, gh, workspace, hint, h.Home); resolved != nil {
			id = *resolved
		}
	}
	if id == "" {
		return nil, logs, invalid("review_run: no repo_id; pass repo_id or a working_directory/worktree_path under a registered repo, or declare repos on the run")
	}
	wt, ok := stringSpec(p, "worktree_path")
	if !ok {
		wt, ok = firstPRString(m, "worktree", "worktree_path", "working_directory")
	}
	if !ok || strings.TrimSpace(wt) == "" {
		wt = runCWD
	} else {
		wt = expandAgentTilde(wt, h.Home)
	}
	base, ok := stringSpec(p, "base")
	if !ok {
		base, _ = stringSpec(m, "base")
	}
	base = strings.TrimSpace(base)
	wanted := runBase
	if base != "" {
		wanted = &base
	}
	return []WorkflowReviewTarget{{RepoID: id, Worktree: wt, Base: wanted}}, logs, nil
}
