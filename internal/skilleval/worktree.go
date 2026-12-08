package skilleval

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"otto/internal/core"
	"otto/internal/fsidentity"
	"otto/internal/gitcmd"
	"otto/internal/gitrun"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/skillmodel"
	"otto/internal/transcript"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Worktrees owns only paths selected by an admitted evaluation. It never treats
// a user-owned working/path target as a disposable managed worktree.
type Worktrees struct{ Home, TempDir, ScratchDir string }

func (w Worktrees) ScratchPath() (string, error) {
	if p := strings.TrimSpace(w.ScratchDir); utf8.ValidString(w.ScratchDir) && p != "" {
		return p, nil
	}
	if w.Home == "" {
		return "", core.Error{Kind: core.Internal, Detail: "cannot resolve home directory for scratch repo"}
	}
	return transcript.JoinPath(w.Home, "Otto", "SkillsEvaluator"), nil
}
func gitOutput(ctx context.Context, args ...string) ([]byte, []byte, bool, error) {
	cmd := gitcmd.HardenedCommand(ctx, args...)
	var out, errout bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errout
	e := gitrun.Run(ctx, cmd)
	if e == nil {
		return out.Bytes(), errout.Bytes(), true, nil
	}
	var exit *exec.ExitError
	if errors.As(e, &exit) {
		return out.Bytes(), errout.Bytes(), false, nil
	}
	return out.Bytes(), errout.Bytes(), false, e
}
func isGitRepo(ctx context.Context, path string) bool {
	_, _, ok, _ := gitOutput(ctx, "-C", path, "rev-parse", "--is-inside-work-tree")
	return ok
}
func hasHead(ctx context.Context, path string) bool {
	_, _, ok, _ := gitOutput(ctx, "-C", path, "rev-parse", "--verify", "HEAD")
	return ok
}
func firstErrorLine(b []byte) string {
	s := rustutf8.Lossy(b)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
func (w Worktrees) ensureScratch(ctx context.Context) (string, error) {
	path, e := w.ScratchPath()
	if e != nil {
		return "", e
	}
	if e = os.MkdirAll(path, 0777); e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "create scratch dir: " + sourceIOError(e)}
	}
	if !isGitRepo(ctx, path) {
		_, stderr, ok, e := gitOutput(ctx, "-C", path, "init")
		if e != nil {
			return "", core.Error{Kind: core.Internal, Detail: "git init: " + sourceIOError(e)}
		}
		if !ok {
			return "", core.Error{Kind: core.Upstream, Detail: "git init failed in " + path + ": " + firstErrorLine(stderr)}
		}
	}
	if !hasHead(ctx, path) {
		_ = os.WriteFile(transcript.JoinPath(path, "README.md"), []byte("# Otto Skills Evaluator scratch repo\n\nOtto creates git worktrees here to run skill evaluations when the workspace root is not a git repository. Safe to delete.\n"), 0666)
		_, _, _, _ = gitOutput(ctx, "-C", path, "add", "-A")
		_, stderr, ok, e := gitOutput(ctx, "-C", path, "-c", "user.email=otto@localhost", "-c", "user.name=Otto", "commit", "-m", "Initialize Otto Skills Evaluator scratch repo")
		if e != nil {
			return "", core.Error{Kind: core.Internal, Detail: "git commit: " + sourceIOError(e)}
		}
		if !ok {
			return "", core.Error{Kind: core.Upstream, Detail: "could not create initial commit in scratch repo: " + firstErrorLine(stderr)}
		}
	}
	return path, nil
}
func (w Worktrees) ResolveBase(ctx context.Context, root string) (string, bool, error) {
	if isGitRepo(ctx, root) && hasHead(ctx, root) {
		return root, false, nil
	}
	p, e := w.ensureScratch(ctx)
	return p, true, e
}
func (w Worktrees) Add(ctx context.Context, repo, base, dest string) error {
	if p := transcript.ParentPath(dest); p != nil {
		_ = os.MkdirAll(*p, 0777)
	}
	_, stderr, ok, e := gitOutput(ctx, "-C", repo, "worktree", "add", "--detach", dest, base)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "spawn git worktree: " + sourceIOError(e)}
	}
	if !ok {
		return core.Error{Kind: core.Upstream, Detail: "git worktree add failed: " + firstErrorLine(stderr)}
	}
	return nil
}
func objectString(v any, key string) string {
	switch o := v.(type) {
	case *orderedjson.Object:
		x, _ := o.Get(key)
		s, _ := x.(string)
		return s
	case map[string]any:
		s, _ := o[key].(string)
		return s
	}
	return ""
}
func targetKind(v any) string {
	switch o := v.(type) {
	case *orderedjson.Object:
		x, _ := o.Get("target")
		return objectString(x, "kind")
	case map[string]any:
		return objectString(o["target"], "kind")
	}
	return ""
}
func (w Worktrees) Cleanup(ctx context.Context, repo string, v skillmodel.SkillEval) {
	if v.Mode == "score_only" && targetKind(v.Config) != "branch" {
		return
	}
	removed := false
	for _, it := range v.Iterations {
		if it.WorktreePath == nil {
			continue
		}
		leaf := "score"
		if v.Mode != "score_only" {
			leaf = "iter" + strconv.FormatUint(uint64(it.Iter), 10)
		}
		expected := transcript.JoinPath(w.TempDir, "otto-skilleval", v.ID, leaf)
		if !transcript.PathEqual(*it.WorktreePath, expected) {
			continue
		}
		root, e := fsidentity.Canonical(w.TempDir)
		if e != nil {
			continue
		}
		actual, e := fsidentity.Canonical(*it.WorktreePath)
		if e != nil {
			continue
		}
		if !transcript.PathEqual(actual, transcript.JoinPath(root, "otto-skilleval", v.ID, leaf)) {
			continue
		}
		_, _, _, _ = gitOutput(ctx, "-C", repo, "worktree", "remove", "--force", *it.WorktreePath)
		_ = os.RemoveAll(*it.WorktreePath)
		removed = true
	}
	if removed {
		_, _, _, _ = gitOutput(ctx, "-C", repo, "worktree", "prune")
	}
}
