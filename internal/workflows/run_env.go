package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/workspaces"
	"strings"
)

// Derived admission input is owned by this driver, never substituted for the
// caller's persisted WorkflowRun.Input. Agent and Git nodes borrow the same
// admitted cwd/base even when upstream node outputs contain other fields.
func (s *Service) setRunInput(runID string, input json.RawMessage) {
	s.mu.Lock()
	b := s.budgets[runID]
	s.mu.Unlock()
	if b != nil {
		b.mu.Lock()
		b.runInput = cloneRaw(input)
		b.mu.Unlock()
	}
}
func (s *Service) cachedRunInput(runID string) json.RawMessage {
	s.mu.Lock()
	b := s.budgets[runID]
	s.mu.Unlock()
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.runInput) == 0 {
		return nil
	}
	return cloneRaw(b.runInput)
}

func (s *Service) runInput(runID string, wf Workflow, r WorkflowRun) json.RawMessage {
	if input := s.cachedRunInput(runID); input != nil {
		return input
	}
	return seedInput(wf.Graph, r.Input)
}
func (s *Service) nodeDefaultProvider(ctx context.Context, runID string, ws workspaces.Workspace) string {
	s.mu.Lock()
	b := s.budgets[runID]
	s.mu.Unlock()
	if b != nil && b.providerResolved {
		return b.provider
	}
	return s.o.Providers.ResolveDefaultIgnoringSettingsError(ctx, &ws)
}
func (s *Service) isolateGitInput(ctx context.Context, r WorkflowRun, input json.RawMessage, files *RunContextFiles) (json.RawMessage, []string) {
	m := bindingFields(input)
	declared := ParseRepoEntries(m["repos"])
	if len(declared) == 0 {
		if wd, ok := stringSpec(m, "working_directory"); ok {
			for _, path := range splitWorkingDirectories(wd) {
				declared = append(declared, RepoEntry{Repo: path, Kind: "worktree", Name: path})
			}
		}
	}
	h := s.gitHost()
	entries := resolveWorkflowEntries(ctx, h, r.WorkspaceID, declared, prBase(m, nil), s.o.Agents.Home)
	primary, failures := provisionWorkflowWorktrees(ctx, h, r.ID, entries, s.o.DataDir)
	files.SetRepos(entries)
	if len(failures) > 0 {
		return input, failures
	}
	input = SeedInputFromEntries(input, entries)
	if primary != nil {
		m := overlayObject(input)
		m.Set("working_directory", *primary)
		input = encodeRaw(m)
	}
	return input, nil
}

func splitWorkingDirectories(text string) []string {
	paths := []string{}
	for _, path := range strings.Split(strings.TrimSpace(text), ",") {
		if path = strings.TrimSpace(path); path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}
