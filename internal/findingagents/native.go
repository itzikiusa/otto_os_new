package findingagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/ownedcommand"
	"otto/internal/rustutf8"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"strings"
	"time"
)

type CommandRunner interface {
	Run(context.Context, ownedcommand.Command) (ownedcommand.Output, error)
	Close(context.Context) error
}

// WorktreeProvisioner isolates worktree creation from otto/internal/gitservice.
type WorktreeProvisioner func(ctx context.Context, repo, worktreePath, branch string) (string, error)

type NativeHost struct {
	o          NativeHostOptions
	workspaces *workspaces.Repo
}

func NewNativeHost(o NativeHostOptions) (*NativeHost, error) {
	if o.Store == nil || o.Manager == nil || !o.Manager.UsesStore(o.Store) || o.Runner == nil {
		return nil, errors.New("finding native host requires actual shared manager, state, command runner and worktree root")
	}
	o.normalizeGit()
	return &NativeHost{o: o, workspaces: workspaces.New(o.Store)}, nil
}
func (h *NativeHost) Close(ctx context.Context) error { return h.o.Runner.Close(ctx) }
func (h *NativeHost) git(ctx context.Context, dir string, args ...string) (ownedcommand.Output, error) {
	return h.o.Runner.Run(ctx, ownedcommand.Command{Program: h.o.gitBinary(), Args: append([]string{"-C", dir}, args...), HardenGit: true})
}
func (h *NativeHost) Head(ctx context.Context, dir string) *string {
	out, e := h.git(ctx, dir, "rev-parse", "HEAD")
	if e != nil || out.ExitCode != 0 {
		return nil
	}
	sha := strings.TrimSpace(rustutf8.Lossy(out.Stdout))
	if sha == "" {
		return nil
	}
	return &sha
}
func (h *NativeHost) TestFiles(ctx context.Context, dir string) []string {
	out, e := h.git(ctx, dir, "ls-files")
	if e != nil || out.ExitCode != 0 {
		return []string{}
	}
	var files []string
	for _, line := range strings.Split(rustutf8.Lossy(out.Stdout), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if IsTestPath(line) {
			files = append(files, line)
		}
	}
	return files
}
func (h *NativeHost) Provision(ctx context.Context, repo, id string) (string, string, error) {
	wt := h.o.WorktreeTempDir
	if wt != "" && !strings.HasSuffix(wt, "/") {
		wt += "/"
	}
	wt += "otto-fix-" + id
	base, e := h.o.provisionWorktree(ctx, repo, wt, "otto/fix/"+id)
	if e != nil {
		return "", "", e
	}
	if current := h.Head(ctx, wt); current != nil {
		base = *current
	}
	return wt, base, nil
}
func (h *NativeHost) Create(ctx context.Context, s SessionSpec) *string {
	ws, e := h.workspaces.Get(ctx, s.WorkspaceID)
	if e != nil {
		return nil
	}
	metadata, _ := json.Marshal(map[string]any{"source": "finding", "finding_id": s.FindingID, "action": s.Action})
	session, e := h.o.Manager.Create(ctx, ws, s.UserID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &s.Provider, CWD: &s.CWD, Meta: metadata}, nil)
	if e != nil {
		return nil
	}
	return &session.ID
}
func (h *NativeHost) Submit(ctx context.Context, id, prompt string) bool {
	return h.o.Manager.SubmitPrompt(ctx, id, prompt)
}
func (h *NativeHost) Verify(ctx context.Context, worktree, test string) (string, error) {
	plan, ok := CargoTestPlan(worktree, test)
	if !ok {
		return "", fmt.Errorf("no runner for linked test `%s` — only Rust (cargo) tests can be verified automatically", test)
	}
	args := []string{"test"}
	if plan.Manifest != "" {
		args = append(args, "--manifest-path", plan.Manifest)
	}
	args = append(args, plan.Args...)
	out, e := h.o.Runner.Run(ctx, ownedcommand.Command{Program: "cargo", Args: args, Dir: worktree, Timeout: 20 * time.Minute})
	if e != nil {
		if errors.Is(e, context.DeadlineExceeded) && ctx.Err() == nil {
			return "", errors.New("linked test timed out after 20m")
		}
		return "", fmt.Errorf("could not run cargo test: %v", e)
	}
	if out.ExitCode != 0 {
		return "", fmt.Errorf("linked test `%s` failed", test)
	}
	n := CargoTestsPassed(rustutf8.Lossy(out.Stdout) + "\n" + rustutf8.Lossy(out.Stderr))
	if n == 0 {
		return "", fmt.Errorf("linked test `%s` matched no tests (0 run) — not evidence of a fix", test)
	}
	suffix := "s"
	if n == 1 {
		suffix = ""
	}
	return fmt.Sprintf("%d test%s passed", n, suffix), nil
}
