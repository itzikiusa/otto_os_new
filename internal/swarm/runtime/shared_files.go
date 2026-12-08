package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"otto/internal/events"
	"otto/internal/keyedlocks"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
)

type branchFiles struct {
	agent string
	files map[string]struct{}
}
type sharedState struct {
	branches  map[string]branchFiles
	announced map[string]struct{}
}
type SharedFiles struct {
	mu     sync.Mutex
	swarms map[string]*sharedState
}
type SharedWarning struct {
	Body  string
	Files []string
}

func NewSharedFiles() *SharedFiles { return &SharedFiles{swarms: map[string]*sharedState{}} }

var sharedFiles = NewSharedFiles()

func (s *SharedFiles) Record(swarm, branch, agent string, paths []string) []SharedWarning {
	out := []SharedWarning{}
	if len(paths) == 0 {
		return out
	}
	files := map[string]struct{}{}
	for _, path := range paths {
		files[path] = struct{}{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.swarms[swarm]
	if state == nil {
		state = &sharedState{branches: map[string]branchFiles{}, announced: map[string]struct{}{}}
		s.swarms[swarm] = state
	}
	for otherBranch, other := range state.branches {
		if otherBranch == branch {
			continue
		}
		overlap := []string{}
		for path := range files {
			if _, ok := other.files[path]; ok {
				overlap = append(overlap, path)
			}
		}
		if len(overlap) == 0 {
			continue
		}
		sort.Strings(overlap)
		pair := []string{branch, otherBranch}
		sort.Strings(pair)
		key := pair[0] + "|" + pair[1] + "|" + strings.Join(overlap, ",")
		if _, ok := state.announced[key]; ok {
			continue
		}
		state.announced[key] = struct{}{}
		shown := make([]string, min(8, len(overlap)))
		for i := range shown {
			shown[i] = "`" + overlap[i] + "`"
		}
		body := fmt.Sprintf("⚠️ %s and %s both modified %d shared file(s): %s — coordinate before merge.", agent, other.agent, len(overlap), strings.Join(shown, ", "))
		out = append(out, SharedWarning{body, overlap})
	}
	state.branches[branch] = branchFiles{agent, files}
	return out
}
func (s *SharedFiles) ForgetBranch(swarm, branch string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.swarms[swarm]
	if state == nil {
		return
	}
	delete(state.branches, branch)
	for key := range state.announced {
		parts := strings.SplitN(key, "|", 3)
		if len(parts) > 0 && parts[0] == branch || len(parts) > 1 && parts[1] == branch {
			delete(state.announced, key)
		}
	}
	if len(state.branches) == 0 {
		delete(s.swarms, swarm)
	}
}
func (s *SharedFiles) ForgetSwarm(swarm string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.swarms, swarm)
}
func (s *SharedFiles) TrackedSwarms() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.swarms) }
func (h *Host) DetectSharedFiles(parent context.Context, row swarmrepo.Swarm, agent swarmrepo.SwarmAgent, task *swarmrepo.SwarmTask, cwd CWDInfo) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	h.detectSharedFiles(ctx, row, agent, task, cwd)
}
func (h *Host) detectSharedFiles(ctx context.Context, row swarmrepo.Swarm, agent swarmrepo.SwarmAgent, task *swarmrepo.SwarmTask, cwd CWDInfo) {
	if cwd.Branch == nil || cwd.IntegrationBranch == nil {
		return
	}
	git := h.localGit(ctx, cwd.Path)
	defer git.Close()
	files, e := git.ChangedFiles(ctx, *cwd.IntegrationBranch)
	if e != nil || len(files) == 0 {
		return
	}
	warnings := sharedFiles.Record(row.ID, *cwd.Branch, agent.Name, files)
	var project, tid *string
	if task != nil {
		project = &task.ProjectID
		tid = &task.ID
	}
	for _, warning := range warnings {
		meta, _ := json.Marshal(map[string]any{"event": "shared_files", "files": warning.Files, "branch": *cwd.Branch})
		h.SystemPostMeta(ctx, row.ID, project, tid, "shared", warning.Body, meta)
	}
}
func (h *Host) SystemPostMeta(ctx context.Context, swarm string, project, task *string, kind, body string, meta json.RawMessage) {
	row, e := h.options.Repository.GetSwarm(ctx, swarm)
	if e != nil {
		return
	}
	message, e := h.options.Repository.CreateMessage(ctx, swarmrepo.NewMessage{SwarmID: swarm, WorkspaceID: row.WorkspaceID, ProjectID: project, TaskID: task, Kind: kind, Body: body, Meta: meta})
	if e != nil {
		return
	}
	raw, e := json.Marshal(message)
	if e == nil {
		_, _ = h.options.Events.Publish(events.SwarmMessagePosted{WorkspaceID: row.WorkspaceID, SwarmID: swarm, Message: raw})
	}
}
func (h *Host) emitTask(ctx context.Context, id string) {
	task, e := h.options.Repository.GetTask(ctx, id)
	if e != nil {
		return
	}
	raw, e := json.Marshal(task)
	if e == nil {
		_, _ = h.options.Events.Publish(events.SwarmTaskUpdated{WorkspaceID: task.WorkspaceID, SwarmID: task.SwarmID, ProjectID: task.ProjectID, Task: raw})
	}
}

type MergeOutcome struct {
	Status            string
	ConflictedFiles   []string
	IntegrationBranch string
	Note              *string
}

func mergeError(branch, note string) MergeOutcome {
	return MergeOutcome{Status: "error", ConflictedFiles: []string{}, IntegrationBranch: branch, Note: &note}
}

var mergeLocks = keyedlocks.New[string]()

func (h *Host) MergeTaskBranch(parent context.Context, row swarmrepo.Swarm, project swarmrepo.SwarmProject, agentBranch string) MergeOutcome {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return mergeError(swarm.IntegrationBranchName(row, project), e.Error())
	}
	defer release()
	return h.mergeTaskBranch(ctx, row, project, agentBranch)
}
func (h *Host) mergeTaskBranch(ctx context.Context, row swarmrepo.Swarm, project swarmrepo.SwarmProject, agentBranch string) MergeOutcome {
	worktree, branch, e := h.ensureIntegrationWorktree(ctx, row, project)
	if e != nil {
		return mergeError(swarm.IntegrationBranchName(row, project), "integration worktree: "+e.Error())
	}
	repo := ""
	if project.RepoPath != nil {
		repo = *project.RepoPath
	}
	guard, e := mergeLocks.Lock(ctx, repo+"::"+branch)
	if e != nil {
		return mergeError(branch, e.Error())
	}
	defer guard.Close()
	git := h.localGit(ctx, worktree)
	defer git.Close()
	if upToDate, e := git.MergePreviewUpToDate(ctx, agentBranch, branch); e == nil && upToDate {
		return MergeOutcome{Status: "up_to_date", ConflictedFiles: []string{}, IntegrationBranch: branch}
	}
	result, e := mergeOrBackOutWith(ctx, git, agentBranch, branch)
	if e != nil {
		return mergeError(branch, "merge: "+e.Error())
	}
	if result.Status == "merged" {
		sharedFiles.ForgetBranch(row.ID, agentBranch)
	}
	return MergeOutcome{Status: result.Status, ConflictedFiles: result.ConflictedFiles, IntegrationBranch: branch, Note: result.Note}
}
func mergeOrBackOutWith(ctx context.Context, git SwarmGitWorktree, source, target string) (SwarmMergeResult, error) {
	result, e := git.MergeCommit(ctx, source, target)
	if e != nil {
		return result, e
	}
	if result.Status == "conflicts" {
		if e = git.AbortMerge(context.WithoutCancel(ctx)); e != nil {
			slog.Warn("swarm abort conflicted merge failed", "source", source, "target", target, "error", e)
		}
	}
	return result, nil
}
