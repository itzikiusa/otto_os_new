package gitservice

import (
	"context"
	"fmt"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strconv"
	"strings"
)

type RecoveryEntry struct {
	SHA      string `json:"sha"`
	Selector string `json:"selector"`
	Subject  string `json:"subject"`
}
type PlanCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Action  string `json:"action"`
}
type InteractivePlan struct {
	HeadSHA string       `json:"head_sha"`
	OntoSHA string       `json:"onto_sha"`
	BaseSHA string       `json:"base_sha"`
	Commits []PlanCommit `json:"commits"`
}
type BisectState struct {
	Active         bool    `json:"active"`
	CurrentSHA     string  `json:"current_sha"`
	CurrentSubject string  `json:"current_subject"`
	Finished       bool    `json:"finished"`
	FirstBad       *string `json:"first_bad"`
	Remaining      *uint64 `json:"remaining"`
	Log            string  `json:"log"`
	Output         string  `json:"output"`
}
type BisectRequest struct {
	Op           string  `json:"op"`
	Good         *string `json:"good"`
	Bad          *string `json:"bad"`
	ExpectedHead *string `json:"expected_head"`
}

func (g *LocalGit) RecoveryLog(ctx context.Context, limit, skip uint64) ([]RecoveryEntry, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	text, err := g.RunRead(ctx, []string{"reflog", "show", "--format=%H%x09%gD%x09%gs", fmt.Sprint("--max-count=", limit), fmt.Sprint("--skip=", skip), "HEAD"})
	if err != nil {
		return nil, err
	}
	result := []RecoveryEntry{}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		cols := strings.SplitN(line, "\t", 3)
		if len(cols) == 3 {
			result = append(result, RecoveryEntry{cols[0], cols[1], cols[2]})
		}
	}
	return result, nil
}
func (g *LocalGit) workingDirty(ctx context.Context) (bool, error) {
	status, err := g.Status(ctx)
	return len(status.Changes) > 0, err
}
func (g *LocalGit) requireIdleClean(ctx context.Context) error {
	state, err := g.BisectState(ctx)
	if err != nil {
		return err
	}
	if g.OperationInProgress() != nil || state.Active {
		return core.Error{Kind: core.Conflict, Detail: "finish or abort the current Git operation first"}
	}
	dirty, err := g.workingDirty(ctx)
	if err != nil {
		return err
	}
	if dirty {
		return core.Error{Kind: core.Conflict, Detail: "commit or stash your changes first"}
	}
	return nil
}
func (g *LocalGit) InteractivePlan(ctx context.Context, onto string) (InteractivePlan, error) {
	plan := InteractivePlan{Commits: []PlanCommit{}}
	var err error
	plan.HeadSHA, err = g.ResolveCommit(ctx, "HEAD")
	if err != nil {
		return plan, err
	}
	plan.OntoSHA, err = g.ResolveCommit(ctx, onto)
	if err != nil {
		return plan, err
	}
	base, err := g.RunRead(ctx, []string{"merge-base", plan.HeadSHA, plan.OntoSHA})
	if err != nil {
		return plan, err
	}
	plan.BaseSHA = strings.TrimSpace(base)
	span := plan.BaseSHA + ".." + plan.HeadSHA
	merges, err := g.RunRead(ctx, []string{"rev-list", "--merges", span})
	if err != nil {
		return plan, err
	}
	if strings.TrimSpace(merges) != "" {
		return plan, core.Error{Kind: core.Invalid, Detail: "interactive planning currently requires linear history; this range contains merge commits"}
	}
	text, err := g.RunRead(ctx, []string{"log", "--no-show-signature", "--reverse", "--format=%H%x09%s", span, "--"})
	if err != nil {
		return plan, err
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		sha, subject, ok := strings.Cut(line, "\t")
		if ok {
			plan.Commits = append(plan.Commits, PlanCommit{sha, subject, "pick"})
		}
	}
	return plan, nil
}
func (g *LocalGit) StartInteractiveRebase(ctx context.Context, plan InteractivePlan) (RepoStatus, error) {
	empty := RepoStatus{}
	if err := g.requireIdleClean(ctx); err != nil {
		return empty, err
	}
	fresh, err := g.InteractivePlan(ctx, plan.OntoSHA)
	if err != nil {
		return empty, err
	}
	if fresh.HeadSHA != plan.HeadSHA || fresh.BaseSHA != plan.BaseSHA {
		return empty, core.Error{Kind: core.Conflict, Detail: "the branch changed since preview — preview again"}
	}
	expected := map[string]bool{}
	for _, commit := range fresh.Commits {
		expected[commit.SHA] = true
	}
	valid := len(plan.Commits) > 0 && len(expected) == len(plan.Commits)
	for _, commit := range plan.Commits {
		if !expected[commit.SHA] {
			valid = false
		}
		delete(expected, commit.SHA)
		if commit.Action != "pick" && commit.Action != "squash" && commit.Action != "edit" {
			valid = false
		}
	}
	if !valid || len(expected) > 0 {
		return empty, core.Error{Kind: core.Invalid, Detail: "the plan must contain every previewed commit exactly once"}
	}
	if plan.Commits[0].Action == "squash" {
		return empty, core.Error{Kind: core.Invalid, Detail: "the first commit cannot squash into a previous commit"}
	}
	// Git consumes this file during the synchronous owned write; cancellation of
	// the HTTP requester cannot remove it while the rewrite is still running.
	todo, err := os.CreateTemp("", "otto-rebase-todo-*")
	if err != nil {
		return empty, core.Error{Kind: core.Internal, Detail: err.Error()}
	}
	defer os.Remove(todo.Name())
	for _, commit := range plan.Commits {
		if _, err = fmt.Fprintf(todo, "%s %s\n", commit.Action, commit.SHA); err != nil {
			todo.Close()
			return empty, err
		}
	}
	if err = todo.Close(); err != nil {
		return empty, err
	}
	_, err = g.run(ctx, []string{"rebase", "--interactive", "--onto", fresh.OntoSHA, fresh.BaseSHA}, nil, []string{"GIT_SEQUENCE_EDITOR=cp \"$OTTO_REBASE_TODO\"", "OTTO_REBASE_TODO=" + todo.Name(), "GIT_EDITOR=true"}, localWrite)
	if err != nil {
		paths, pathErr := g.ConflictedPaths(g.lifecycle)
		if pathErr != nil {
			return empty, pathErr
		}
		if len(paths) == 0 {
			return empty, err
		}
	}
	return g.Status(g.lifecycle)
}
func (g *LocalGit) SkipRebase(ctx context.Context) (RepoStatus, error) {
	op := g.OperationInProgress()
	if op == nil || *op != "rebase" {
		return RepoStatus{}, core.Error{Kind: core.Conflict, Detail: "no rebase in progress"}
	}
	paths, err := g.ConflictedPaths(ctx)
	if err != nil {
		return RepoStatus{}, err
	}
	if len(paths) == 0 {
		if _, err = g.StashBackup(ctx, "otto: backup before rebase skip"); err != nil {
			return RepoStatus{}, err
		}
	}
	_, err = g.run(ctx, []string{"rebase", "--skip"}, nil, []string{"GIT_EDITOR=true"}, localWrite)
	if err != nil {
		paths, pathErr := g.ConflictedPaths(g.lifecycle)
		if pathErr != nil {
			return RepoStatus{}, pathErr
		}
		if len(paths) == 0 {
			return RepoStatus{}, err
		}
	}
	return g.Status(g.lifecycle)
}
func (g *LocalGit) BisectState(ctx context.Context) (BisectState, error) {
	state := BisectState{}
	gd := g.gitDir()
	if gd == "" {
		return state, core.Error{Kind: core.NotFound, Detail: "Git directory unavailable"}
	}
	_, err := os.Stat(filepath.Join(gd, "BISECT_START"))
	state.Active = err == nil
	state.CurrentSHA, err = g.ResolveCommit(ctx, "HEAD")
	if err != nil {
		if !state.Active {
			return BisectState{}, nil
		}
		return state, err
	}
	subject, err := g.RunRead(ctx, []string{"show", "-s", "--format=%s", "HEAD"})
	if err != nil {
		return state, err
	}
	state.CurrentSubject = strings.TrimSpace(subject)
	if !state.Active {
		return state, nil
	}
	state.Log, err = g.RunRead(ctx, []string{"bisect", "log"})
	if err != nil {
		return state, err
	}
	for _, line := range strings.Split(state.Log, "\n") {
		for _, prefix := range []string{"# first bad commit: [", "# first 'bad' commit: ["} {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				if sha, _, ok := strings.Cut(rest, "]"); ok {
					state.FirstBad = &sha
				}
			}
		}
	}
	state.Finished = state.FirstBad != nil
	goods, err := g.RunRead(ctx, []string{"for-each-ref", "--format=%(objectname)", "refs/bisect/good-*"})
	if err != nil {
		return state, err
	}
	args := append([]string{"rev-list", "--count", "refs/bisect/bad", "--not"}, strings.Fields(goods)...)
	if text, err := g.RunRead(ctx, args); err == nil {
		if n, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64); err == nil {
			state.Remaining = &n
		}
	}
	data, _ := os.ReadFile(filepath.Join(gd, "otto-bisect-output"))
	state.Output = string(data)
	return state, nil
}
func (g *LocalGit) BisectAction(ctx context.Context, req BisectRequest) (BisectState, error) {
	state, err := g.BisectState(ctx)
	if err != nil {
		return state, err
	}
	var output string
	switch req.Op {
	case "start":
		if err = g.requireIdleClean(ctx); err != nil {
			return state, err
		}
		if req.Good == nil {
			return state, core.Error{Kind: core.Invalid, Detail: "choose a known good revision"}
		}
		if req.Bad == nil {
			return state, core.Error{Kind: core.Invalid, Detail: "choose a known bad revision"}
		}
		good, e := g.ResolveCommit(ctx, *req.Good)
		if e != nil {
			return state, e
		}
		bad, e := g.ResolveCommit(ctx, *req.Bad)
		if e != nil {
			return state, e
		}
		ancestor, e := g.raw(ctx, []string{"merge-base", "--is-ancestor", good, bad}, nil, nil, localRead)
		if e != nil {
			return state, e
		}
		if good == bad || ancestor.code != 0 {
			return state, core.Error{Kind: core.Invalid, Detail: "the good revision must be an ancestor of the bad revision"}
		}
		output, err = g.Run(ctx, []string{"bisect", "start", bad, good})
	case "reset":
		if !state.Active {
			return state, core.Error{Kind: core.Conflict, Detail: "no bisect in progress"}
		}
		dirty, e := g.workingDirty(ctx)
		if e != nil {
			return state, e
		}
		if dirty {
			return state, core.Error{Kind: core.Conflict, Detail: "commit or stash your test changes before ending bisect"}
		}
		output, err = g.Run(ctx, []string{"bisect", "reset"})
	case "good", "bad", "skip":
		if !state.Active || state.Finished {
			return state, core.Error{Kind: core.Conflict, Detail: "no unfinished bisect in progress"}
		}
		if req.ExpectedHead == nil || *req.ExpectedHead != state.CurrentSHA {
			return state, core.Error{Kind: core.Conflict, Detail: "the bisect candidate changed — refresh before marking"}
		}
		dirty, e := g.workingDirty(ctx)
		if e != nil {
			return state, e
		}
		if dirty {
			return state, core.Error{Kind: core.Conflict, Detail: "commit or stash your test changes before marking a candidate"}
		}
		out, e := g.raw(ctx, []string{"bisect", req.Op}, nil, nil, localWrite)
		if e != nil {
			return state, e
		}
		if out.code != 0 && out.code != 2 {
			return state, classifyError(string(out.stderr), string(out.stdout), out.code)
		}
		output = string(out.stdout) + "\n" + string(out.stderr)
	default:
		return state, core.Error{Kind: core.Invalid, Detail: "unknown bisect operation"}
	}
	if err != nil {
		return state, err
	}
	if gd := g.gitDir(); gd != "" {
		if err = os.WriteFile(filepath.Join(gd, "otto-bisect-output"), []byte(output), 0600); err != nil {
			return state, core.Error{Kind: core.Internal, Detail: err.Error()}
		}
	}
	return g.BisectState(g.lifecycle)
}
