package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/prdraft"
	"otto/internal/settings"
	"strings"
)

type prTarget struct {
	id, worktree string
	base         *string
}

func firstPRString(m map[string]json.RawMessage, keys ...string) (string, bool) {
	for _, key := range keys {
		if v, ok := stringSpec(m, key); ok {
			return v, true
		}
	}
	return "", false
}
func prBase(m map[string]json.RawMessage, fallback *string) *string {
	if value, ok := stringSpec(m, "base"); ok && strings.TrimSpace(value) != "" {
		trimmed := strings.TrimSpace(value)
		return &trimmed
	}
	return fallback
}
func (s *Service) executeGitPR(ctx context.Context, runID string, node Node, input json.RawMessage, files *RunContextFiles) (json.RawMessage, []string, error) {
	h := s.gitHost()
	if h == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: git_pr (actual Git workflow host unavailable)")
	}
	r, e := s.o.Store.GetRun(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	wf, e := s.o.Store.DefinitionForRun(ctx, r)
	if e != nil {
		return nil, nil, e
	}
	ws, e := s.o.Workspaces.Get(ctx, r.WorkspaceID)
	if e != nil {
		return nil, nil, e
	}
	user := s.agentActor(ctx, r, wf)
	p, m := bindingFields(node.Params), bindingFields(input)
	runCWD := ws.RootPath
	seed := bindingFields(s.runInput(runID, wf, r))
	if cwd, ok := stringSpec(seed, "working_directory"); ok && strings.TrimSpace(cwd) != "" {
		runCWD = expandAgentTilde(cwd, s.o.Agents.Home)
	}
	worktree := runCWD
	if wt, ok := firstPRString(m, "worktree", "worktree_path", "working_directory"); ok && strings.TrimSpace(wt) != "" {
		worktree = expandAgentTilde(wt, s.o.Agents.Home)
	}
	inputBase := prBase(m, prBase(seed, nil))
	targets := CollectPRTargets(node.Params, input)
	if len(targets) == 0 && files != nil {
		declared := files.Repos()
		if msg := AllDeclaredErrored(declared); msg != nil {
			return nil, nil, invalid("git_pr: no declared repos[] entry resolved — " + *msg)
		}
		for _, entry := range declared {
			if entry.Error == nil && entry.RepoID != nil {
				targets = append(targets, EntryToTarget(entry))
			}
		}
	}
	var detect bool
	_ = json.Unmarshal(p["detect_changed"], &detect)
	if detect {
		if rows, e := h.ListRepos(ctx, ws.ID); e == nil {
			for _, repo := range rows {
				targets = append(targets, encodeRaw(map[string]any{"repo_id": repo.ID, "worktree": repo.Path}))
			}
		}
	}
	resolved := []prTarget{}
	notes := []string{}
	seen := map[string]bool{}
	if len(targets) == 0 {
		id, ok := stringSpec(p, "repo_id")
		if !ok {
			id, _ = stringSpec(m, "repo_id")
		}
		if strings.TrimSpace(id) != "" {
			if _, e := h.GetRepo(ctx, id); e != nil {
				return nil, nil, invalid("repo '" + id + "' is not a registered repo")
			}
		} else {
			hint, ok := stringSpec(p, "worktree_path")
			if !ok {
				hint, ok = stringSpec(m, "working_directory")
			}
			if !ok {
				hint = runCWD
			}
			match := resolveWorkflowRepoPath(ctx, h, ws.ID, hint, s.o.Agents.Home)
			if match == nil {
				return nil, nil, invalid("git_pr: no repo_id; pass repo_id or a working_directory/worktree_path under a registered repo")
			}
			id = *match
		}
		resolved = append(resolved, prTarget{id, worktree, prBase(p, inputBase)})
	} else {
		for _, target := range targets {
			tm := bindingFields(target)
			wt := worktree
			if v, ok := firstPRString(tm, "worktree", "worktree_path"); ok && strings.TrimSpace(v) != "" {
				wt = expandAgentTilde(v, s.o.Agents.Home)
			}
			id, ok := stringSpec(tm, "repo_id")
			if !ok || strings.TrimSpace(id) == "" {
				if found := resolveWorkflowRepoPath(ctx, h, ws.ID, wt, s.o.Agents.Home); found != nil {
					id = *found
				} else {
					notes = append(notes, "skipped a target (no registered repo for "+wt+")")
					continue
				}
			}
			if !seen[id] {
				seen[id] = true
				resolved = append(resolved, prTarget{id, wt, prBase(tm, inputBase)})
			}
		}
		if len(resolved) == 0 {
			return nil, nil, invalid("git_pr: no registered repo resolved for any target")
		}
	}
	var open bool
	_ = json.Unmarshal(p["open"], &open)
	logs := []string{}
	prs := []json.RawMessage{}
	opened := uint64(0)
	sessions := []string{}
	// Keep earlier per-repo phase history visible during the next owned turn.
	scope, _ := ctx.Value(agentScopeKey{}).(*agentNodeScope)
	var baseLogs []string
	if scope != nil {
		baseLogs = append([]string(nil), scope.run.Nodes[scope.index].Logs...)
		defer func() { scope.run.Nodes[scope.index].Logs = baseLogs }()
	}
	defer func() {
		if agentStopWanted(node) {
			for _, sid := range sessions {
				_ = s.stopAgentSession(context.WithoutCancel(ctx), sid, runID)
			}
		}
	}()
	provider := s.nodeDefaultProvider(ctx, runID, ws)
	if value, ok := stringSpec(p, "provider"); ok && strings.TrimSpace(value) != "" {
		provider = value
	}
	stall, _ := settings.New(s.o.Store.db).Get(ctx, "wf_step_stall_secs")
	for _, target := range resolved {
		if e := ctx.Err(); e != nil {
			return nil, logs, e
		}
		repo, e := h.GetRepo(ctx, target.id)
		if e != nil {
			notes = append(notes, target.id+": repo missing: "+e.Error())
			continue
		}
		wt := target.worktree
		if strings.TrimSpace(wt) == "" {
			wt = repo.Path
		}
		git := h.OpenWorktree(ctx, wt)
		if nilInterface(git) {
			notes = append(notes, repo.Name+": git runtime is not installed")
			continue
		}
		// Close each owned command service before proceeding to another target.
		func() {
			defer git.Close()
			hooksNote := ""
			if git.WorktreeHooksSkipped(ctx) {
				hooksNote = fmt.Sprintf("⚠ git_pr: %s's hooks live inside its work tree (core.hooksPath, e.g. husky) and did not run for Otto's own commit / push — an agent there can edit them, so unattended runs skip them; CI or your next commit still runs them", repo.Name)
			}
			if workflowDedicatedWorktree(ctx, h, repo, wt) {
				sha, e := git.CommitAllIfDirty(ctx, "chore: commit workflow changes ("+wf.Name+")")
				if e != nil {
					notes = append(notes, repo.Name+": leftover-changes commit failed: "+e.Error())
				} else if sha != nil {
					logs = append(logs, fmt.Sprintf("git_pr: committed leftover worktree changes on %s (%s)", repo.Name, (*sha)[:min(9, len(*sha))]))
					if hooksNote != "" {
						logs = append(logs, hooksNote)
						hooksNote = ""
					}
				}
			}
			prompt, e := prdraft.BuildForRepo(ctx, git, target.base, nil, s.o.Agents.Skills)
			if e != nil {
				notes = append(notes, repo.Name+": nothing to PR ("+e.Error()+")")
				return
			}
			spec := BuildNodeAgentTurn(NodeAgentTurnInput{WorkflowName: wf.Name, RunID: runID, Provider: provider, Prompt: prompt.Text, CWD: wt, Node: node, StuckAfter: AgentStallDuration(stall)})
			if scope != nil {
				scope.run.Nodes[scope.index].Logs = append(append([]string(nil), baseLogs...), logs...)
			}
			result, phase, e := s.runNodeAgent(ctx, r, wf, ws, node, spec)
			logs = append(logs, phase...)
			if result.SessionID != "" {
				sessions = append(sessions, result.SessionID)
			}
			if e != nil {
				notes = append(notes, repo.Name+": PR draft agent failed ("+e.Error()+")")
				return
			}
			title, description := prdraft.ParsePRDraft(result.Reply, prompt.SourceBranch)
			if key := prdraft.JiraKeyFromBranch(prompt.SourceBranch); key != "" {
				title = prdraft.EnsureJiraInSubject(title, key)
			}
			entry := map[string]any{"repo_id": target.id, "repo": repo.Name, "title": title, "description": description, "source_branch": prompt.SourceBranch, "target_branch": prompt.TargetBranch, "opened": false}
			if !open {
				prs = append(prs, encodeRaw(entry))
				logs = append(logs, fmt.Sprintf("git_pr: drafted '%s' on %s (%s → %s)", title, repo.Name, prompt.SourceBranch, prompt.TargetBranch))
				return
			}
			failOpen := func(e error) {
				notes = append(notes, repo.Name+": open failed: "+e.Error())
				entry["error"] = e.Error()
				prs = append(prs, encodeRaw(entry))
			}
			pushHandle, e := h.AuthorizePush(ctx, user, target.id)
			if e != nil {
				failOpen(e)
				return
			}
			if hooksNote != "" {
				logs = append(logs, hooksNote)
			}
			if e := pushHandle.Push(ctx, git); e != nil {
				notes = append(notes, fmt.Sprintf("%s: push of %s failed: %s", repo.Name, prompt.SourceBranch, e))
			} else {
				logs = append(logs, fmt.Sprintf("git_pr: pushed %s to remote for %s", prompt.SourceBranch, repo.Name))
			}
			created, e := h.CreatePR(ctx, user, target.id, WorkflowCreatePRRequest{Title: title, Description: description, SourceBranch: prompt.SourceBranch, TargetBranch: prompt.TargetBranch, AllowUnproven: true})
			if e != nil {
				failOpen(e)
				return
			}
			opened++
			entry["opened"] = true
			entry["number"] = created.Number
			entry["url"] = created.URL
			delete(entry, "description")
			prs = append(prs, encodeRaw(entry))
			logs = append(logs, fmt.Sprintf("git_pr: opened PR #%d '%s' on %s (%s → %s)", created.Number, title, repo.Name, prompt.SourceBranch, prompt.TargetBranch))
		}()
	}
	if len(prs) == 0 {
		return nil, logs, core.Error{Kind: core.Upstream, Detail: "git_pr: no PR could be drafted/opened (" + strings.Join(notes, "; ") + ")"}
	}
	if e := requireOpened(open, opened, prs); e != nil {
		return nil, logs, e
	}
	out := overlayObject(prs[0])
	out.Set("prs", prs)
	out.Set("opened", open && opened > 0)
	out.Set("opened_count", opened)
	ids := []string{}
	for _, target := range resolved {
		ids = append(ids, target.id)
	}
	out.Set("repos", ids)
	if len(notes) > 0 {
		out.Set("notes", notes)
	}
	return encodeRaw(out), logs, nil
}
