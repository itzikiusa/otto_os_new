package gitservice

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type MergePreview struct {
	Conflicts       bool     `json:"conflicts"`
	ConflictedFiles []string `json:"conflicted_files"`
	UpToDate        bool     `json:"up_to_date"`
}
type MergeResult struct {
	Status          string     `json:"status"`
	Commit          *string    `json:"commit"`
	ConflictedFiles []string   `json:"conflicted_files"`
	RepoStatus      RepoStatus `json:"repo_status"`
	Note            *string    `json:"note,omitempty"`
}
type MergeStatus struct {
	Merging         bool     `json:"merging"`
	Op              *string  `json:"op,omitempty"`
	Source          *string  `json:"source"`
	ConflictedFiles []string `json:"conflicted_files"`
}
type ConflictSegment struct {
	Kind                      string
	Lines, Ours, Theirs, Base []string
}

func (s ConflictSegment) MarshalJSON() ([]byte, error) {
	if s.Kind == "context" {
		return json.Marshal(struct {
			Kind  string   `json:"kind"`
			Lines []string `json:"lines"`
		}{s.Kind, nonNil(s.Lines)})
	}
	return json.Marshal(struct {
		Kind   string   `json:"kind"`
		Ours   []string `json:"ours"`
		Theirs []string `json:"theirs"`
		Base   []string `json:"base"`
	}{s.Kind, nonNil(s.Ours), nonNil(s.Theirs), nonNil(s.Base)})
}
func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

type ConflictFile struct {
	OursPresent     bool              `json:"ours_present"`
	TheirsPresent   bool              `json:"theirs_present"`
	WorktreePresent bool              `json:"worktree_present"`
	TrailingNewline bool              `json:"trailing_newline"`
	Path            string            `json:"path"`
	IsBinary        bool              `json:"is_binary"`
	Segments        []ConflictSegment `json:"segments"`
}

func ParseConflictSegments(text string) []ConflictSegment {
	result := []ConflictSegment{}
	contextLines, ours, theirs, base := []string{}, []string{}, []string{}, []string{}
	inside := false
	side := "ours"
	flush := func() {
		if len(contextLines) > 0 {
			result = append(result, ConflictSegment{Kind: "context", Lines: contextLines})
			contextLines = []string{}
		}
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		if !inside {
			if conflictMarker(line, '<') {
				flush()
				inside = true
				side = "ours"
				ours = []string{}
				theirs = []string{}
				base = []string{}
			} else {
				contextLines = append(contextLines, line)
			}
			continue
		}
		switch {
		case conflictMarker(line, '|'):
			side = "base"
		case conflictMarker(line, '='):
			side = "theirs"
		case conflictMarker(line, '>'):
			result = append(result, ConflictSegment{Kind: "conflict", Ours: ours, Theirs: theirs, Base: base})
			inside = false
		default:
			switch side {
			case "ours":
				ours = append(ours, line)
			case "base":
				base = append(base, line)
			case "theirs":
				theirs = append(theirs, line)
			}
		}
	}
	if inside {
		result = append(result, ConflictSegment{Kind: "conflict", Ours: ours, Theirs: theirs, Base: base})
	}
	flush()
	return result
}
func conflictMarker(line string, ch byte) bool {
	line = strings.TrimSuffix(line, "\r")
	rest, ok := strings.CutPrefix(line, strings.Repeat(string(ch), 7))
	return ok && (rest == "" || ch != '=' && strings.HasPrefix(rest, " "))
}
func (g *LocalGit) ConflictedPaths(ctx context.Context) ([]string, error) {
	text, err := g.RunRead(ctx, []string{"diff", "--name-only", "--diff-filter=U", "-z"})
	if err != nil {
		return nil, err
	}
	result := []string{}
	for _, name := range strings.Split(text, "\x00") {
		if name != "" {
			result = append(result, name)
		}
	}
	return result, nil
}
func (g *LocalGit) IsAncestor(ctx context.Context, commit, branch string) (bool, error) {
	if err := guardRef(commit); err != nil {
		return false, err
	}
	if err := guardRef(branch); err != nil {
		return false, err
	}
	out, err := g.raw(ctx, []string{"merge-base", "--is-ancestor", commit, branch}, nil, nil, localRead)
	if err != nil {
		return false, err
	}
	if out.code == 0 {
		return true, nil
	}
	if out.code == 1 {
		return false, nil
	}
	return false, classifyError(string(out.stderr), string(out.stdout), out.code)
}
func (g *LocalGit) MergePreview(ctx context.Context, source, target string) (MergePreview, error) {
	empty := MergePreview{ConflictedFiles: []string{}}
	if err := guardRef(source); err != nil {
		return empty, err
	}
	if err := guardRef(target); err != nil {
		return empty, err
	}
	if yes, _ := g.IsAncestor(ctx, source, target); yes {
		empty.UpToDate = true
		return empty, nil
	}
	out, err := g.raw(ctx, []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", target, source}, nil, nil, localRead)
	if err != nil {
		return empty, err
	}
	if out.code != 1 {
		return empty, nil
	}
	empty.Conflicts = true
	seen := map[string]bool{}
	for i, path := range strings.Split(string(out.stdout), "\x00") {
		if i > 0 && path != "" && !seen[path] {
			seen[path] = true
			empty.ConflictedFiles = append(empty.ConflictedFiles, path)
		}
	}
	return empty, nil
}
func (g *LocalGit) mergeResult(ctx context.Context, status string, commit, note *string, conflicts []string) (MergeResult, error) {
	current, err := g.Status(ctx)
	return MergeResult{Status: status, Commit: commit, ConflictedFiles: nonNil(conflicts), RepoStatus: current, Note: note}, err
}
func (g *LocalGit) Merge(ctx context.Context, source, target, strategy string, autoStash bool) (MergeResult, error) {
	if err := guardRef(source); err != nil {
		return MergeResult{}, err
	}
	if err := guardRef(target); err != nil {
		return MergeResult{}, err
	}
	if strings.TrimSpace(source) == strings.TrimSpace(target) {
		return MergeResult{}, invalid("cannot merge '" + source + "' into itself — pick a different target branch")
	}
	if op := g.OperationInProgress(); op != nil {
		return MergeResult{}, core.Error{Kind: core.Conflict, Detail: "a " + strings.ReplaceAll(*op, "_", "-") + " is already in progress — resolve its conflicts or abort it first"}
	}
	status, err := g.status(ctx, UntrackedRowCap, true)
	if err != nil {
		return MergeResult{}, err
	}
	dirty := false
	for _, file := range status.Changes {
		dirty = dirty || file.Staged || file.Unstaged
	}
	if !dirty {
		return g.mergeInner(ctx, source, target, strategy, nil)
	}
	if !autoStash {
		return MergeResult{}, core.Error{Kind: core.Conflict, Detail: "working tree has uncommitted changes; commit or stash first"}
	}
	origin, err := g.CurrentBranch(ctx)
	if err != nil {
		return MergeResult{}, core.Error{Kind: core.Conflict, Detail: "cannot read HEAD — nothing was stashed"}
	}
	if origin == "HEAD" {
		origin, err = g.RevParse(ctx, "HEAD")
		if err != nil {
			return MergeResult{}, err
		}
	}
	sha, err := g.stashUnique(ctx, "otto: automatic recovery backup")
	if err != nil {
		return MergeResult{}, err
	}
	if sha == nil {
		return MergeResult{}, invalid("nothing to stash — the working tree has no local changes")
	}
	result, err := g.mergeInner(ctx, source, target, strategy, sha)
	if err != nil {
		return result, g.restoreAutostash(ctx, err, *sha, origin)
	}
	return result, nil
}
func (g *LocalGit) mergeInner(ctx context.Context, source, target, strategy string, stash *string) (MergeResult, error) {
	branch, err := g.CurrentBranch(ctx)
	if err != nil {
		return MergeResult{}, err
	}
	if branch != target {
		if err := g.checkoutStock(ctx, target, false); err != nil {
			return MergeResult{}, err
		}
	}
	args := []string{"-c", "merge.conflictStyle=diff3", "merge"}
	switch strategy {
	case "merge_commit":
		args = append(args, "--no-ff", "--no-edit")
	case "ff":
		args = append(args, "--no-edit")
	case "ff_only":
		args = append(args, "--ff-only")
	case "squash":
		args = append(args, "--squash")
	default:
		return MergeResult{}, invalid("bad merge strategy: " + strategy)
	}
	args = append(args, "--end-of-options", source)
	out, err := g.raw(ctx, args, nil, []string{"GIT_TERMINAL_PROMPT=0"}, localWrite)
	if err != nil {
		return MergeResult{}, err
	}
	combined := string(out.stdout) + "\n" + string(out.stderr)
	if out.code == 0 {
		upToDate := strings.Contains(combined, "Already up to date") || strings.Contains(combined, "Already up-to-date")
		var commit *string
		if upToDate && strategy == "merge_commit" {
			targetHead, err := g.RevParse(ctx, "HEAD")
			if err != nil {
				return MergeResult{}, err
			}
			sourceHead, err := g.ResolveCommit(ctx, source)
			if err != nil {
				return MergeResult{}, err
			}
			if targetHead != sourceHead {
				tree, err := g.RevParse(ctx, "HEAD^{tree}")
				if err != nil {
					return MergeResult{}, err
				}
				value, err := g.Run(ctx, []string{"commit-tree", tree, "-p", targetHead, "-p", sourceHead, "-m", "Merge branch '" + source + "' into " + target})
				if err != nil {
					return MergeResult{}, err
				}
				value = strings.TrimSpace(value)
				if _, err := g.Run(ctx, []string{"merge", "--ff-only", value}); err != nil {
					return MergeResult{}, err
				}
				commit = &value
				upToDate = false
			}
		}
		if commit == nil && !upToDate && strategy != "squash" {
			sha, err := g.RevParse(ctx, "HEAD")
			if err != nil {
				return MergeResult{}, err
			}
			commit = &sha
		}
		status := "merged"
		if upToDate {
			status = "up_to_date"
		}
		var note *string
		if stash != nil {
			note = g.popAfterMerge(ctx, *stash)
		}
		return g.mergeResult(ctx, status, commit, note, nil)
	}
	conflicted, err := g.ConflictedPaths(ctx)
	if err != nil {
		return MergeResult{}, err
	}
	if strings.Contains(combined, "CONFLICT") || strings.Contains(combined, "Automatic merge failed") || len(conflicted) > 0 {
		var note *string
		if stash != nil {
			note = ptr("Your uncommitted changes were stashed before the merge, which then conflicted. Resolve the conflicts and commit, then restore your changes from `git stash list` (stash " + (*stash)[:min(12, len(*stash))] + ").")
		}
		return g.mergeResult(ctx, "conflicts", nil, note, conflicted)
	}
	return MergeResult{}, classifyError(string(out.stderr), string(out.stdout), out.code)
}
func (g *LocalGit) ResolveCommit(ctx context.Context, revision string) (string, error) {
	if err := guardRef(revision); err != nil {
		return "", err
	}
	if len(revision) == 40 || len(revision) == 64 {
		if _, err := hex.DecodeString(revision); err == nil {
			return strings.ToLower(revision), nil
		}
	}
	out, err := g.RunRead(ctx, []string{"rev-parse", "--verify", "--end-of-options", revision + "^{commit}"})
	return strings.TrimSpace(out), err
}
func (g *LocalGit) popAfterMerge(ctx context.Context, sha string) *string {
	out, err := g.StashApply(ctx, sha, true)
	if err == nil && !strings.Contains(out, "CONFLICT") {
		return ptr("Your stashed changes were restored; a recovery backup remains in Stashes.")
	}
	return ptr("Merge succeeded, but restoring your stashed changes hit a conflict — they're preserved in `git stash`; resolve the working tree and run `git stash pop` manually.")
}
func (g *LocalGit) restoreAutostash(ctx context.Context, err error, sha, origin string) error {
	here, readErr := g.CurrentBranch(ctx)
	back := readErr == nil && here == origin
	if !back {
		back = g.checkoutStock(ctx, origin, false) == nil
	}
	if back {
		out, restoreErr := g.StashApply(ctx, sha, true)
		if restoreErr == nil && !strings.Contains(out, "CONFLICT") {
			return err
		}
	}
	var domain core.Error
	if errors.As(err, &domain) {
		domain.Detail += " — your uncommitted changes are kept in `git stash list` (stash " + sha[:min(12, len(sha))] + ")"
		return domain
	}
	return err
}
func (g *LocalGit) MergeStatus(ctx context.Context) (MergeStatus, error) {
	op := g.OperationInProgress()
	paths, err := g.ConflictedPaths(ctx)
	if err != nil {
		return MergeStatus{}, err
	}
	result := MergeStatus{Merging: op != nil || len(paths) > 0, Op: op, ConflictedFiles: paths}
	if op == nil {
		return result, nil
	}
	switch *op {
	case "merge":
		if text, err := os.ReadFile(filepath.Join(g.gitDir(), "MERGE_MSG")); err == nil {
			for _, line := range strings.Split(string(text), "\n") {
				if strings.TrimSpace(line) != "" {
					result.Source = ptr(strings.TrimSpace(line))
					break
				}
			}
		}
		if result.Source == nil {
			if sha, err := g.RevParse(ctx, "MERGE_HEAD"); err == nil {
				result.Source = &sha
			}
		}
	case "rebase":
		result.Source = ptr("rebase")
	case "cherry_pick", "revert":
		reference, prefix := "CHERRY_PICK_HEAD", "cherry-pick "
		if *op == "revert" {
			reference, prefix = "REVERT_HEAD", "revert "
		}
		if out, err := g.Run(ctx, []string{"rev-parse", "--short", reference}); err == nil {
			result.Source = ptr(prefix + strings.TrimSpace(out))
		}
	}
	return result, nil
}
func (g *LocalGit) conflictSides(ctx context.Context, path string) (bool, bool, error) {
	if err := guardPath(path); err != nil {
		return false, false, err
	}
	out, err := g.RunRead(ctx, []string{"--literal-pathspecs", "ls-files", "--unmerged", "-z", "--", path})
	if err != nil {
		return false, false, err
	}
	ours, theirs, found := false, false, false
	for _, entry := range strings.Split(out, "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		if !ok || name != path {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 {
			continue
		}
		found = true
		ours = ours || fields[2] == "2"
		theirs = theirs || fields[2] == "3"
	}
	if !found {
		return false, false, core.Error{Kind: core.Conflict, Detail: "this file is no longer conflicted — refresh first"}
	}
	return ours, theirs, nil
}
func (g *LocalGit) safeJoin(path string) (string, error) {
	if filepath.IsAbs(path) {
		return "", invalid("path must be relative: " + path)
	}
	for _, part := range strings.Split(path, string(os.PathSeparator)) {
		if part == ".." {
			return "", invalid("path escapes repo: " + path)
		}
	}
	return filepath.Join(g.path, path), nil
}
func within(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}
func gitComponent(path string) bool {
	for _, part := range strings.Split(path, string(os.PathSeparator)) {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}
func (g *LocalGit) confinedFile(path string, mkdirs bool) (string, error) {
	absolute, err := g.safeJoin(path)
	if err != nil {
		return "", err
	}
	refuse := func(reason string) error { return invalid("refusing path " + path + ": " + reason) }
	if gitComponent(path) {
		return "", refuse("it is inside the git directory")
	}
	root, err := filepath.EvalSymlinks(g.path)
	if err != nil {
		return "", err
	}
	gitDir, _ := filepath.EvalSymlinks(g.gitDir())
	parent := filepath.Dir(absolute)
	existing := parent
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		next := filepath.Dir(existing)
		if next == existing {
			return "", refuse("no existing ancestor")
		}
		existing = next
	}
	real, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	if !within(root, real) {
		return "", refuse("it resolves outside the working tree")
	}
	if gitDir != "" && within(gitDir, real) {
		return "", refuse("it resolves into the git directory")
	}
	relative, _ := filepath.Rel(root, real)
	if gitComponent(relative) {
		return "", refuse("it resolves into the git directory")
	}
	if mkdirs && existing != parent {
		if err := os.MkdirAll(parent, 0755); err != nil {
			return "", err
		}
	}
	if info, err := os.Lstat(absolute); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", refuse("it is a symlink — take a side instead of writing through it")
		}
		if info.IsDir() {
			return "", refuse("it is a directory")
		}
	}
	return absolute, nil
}
func (g *LocalGit) ReadConflict(ctx context.Context, path string) (ConflictFile, error) {
	absolute, err := g.safeJoin(path)
	if err != nil {
		return ConflictFile{}, err
	}
	ours, theirs, err := g.conflictSides(ctx, path)
	if err != nil {
		return ConflictFile{}, err
	}
	_, readableErr := g.confinedFile(path, false)
	readable := readableErr == nil
	if readableErr != nil {
		var domain core.Error
		if !errors.As(readableErr, &domain) || domain.Kind != core.Invalid {
			return ConflictFile{}, readableErr
		}
	}
	var data []byte
	present := false
	if readable {
		data, err = os.ReadFile(absolute)
		if err == nil {
			present = true
		} else if !os.IsNotExist(err) {
			return ConflictFile{}, err
		}
	} else {
		_, err := os.Lstat(absolute)
		present = err == nil
	}
	binary := !readable || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
	segments := []ConflictSegment{}
	if !binary {
		segments = ParseConflictSegments(string(data))
	}
	return ConflictFile{Path: path, IsBinary: binary, OursPresent: ours, TheirsPresent: theirs, WorktreePresent: present, TrailingNewline: bytes.HasSuffix(data, []byte{'\n'}), Segments: segments}, nil
}
func (g *LocalGit) ResolveSide(ctx context.Context, path, side string) error {
	ours, theirs, err := g.conflictSides(ctx, path)
	if err != nil {
		return err
	}
	remove := false
	switch side {
	case "ours":
		remove = !ours
	case "theirs":
		remove = !theirs
	case "delete":
		remove = true
	case "keep":
	default:
		return invalid("bad side: " + side + " (ours|theirs|keep|delete)")
	}
	if remove {
		return g.locked(ctx, []string{"--literal-pathspecs", "rm", "--force", "--", path}, nil)
	}
	if side != "keep" {
		flag := "--ours"
		if side == "theirs" {
			flag = "--theirs"
		}
		if err := g.locked(ctx, []string{"--literal-pathspecs", "checkout", flag, "--", path}, nil); err != nil {
			return err
		}
	} else {
		absolute, err := g.safeJoin(path)
		if err != nil {
			return err
		}
		if _, err := os.Stat(absolute); os.IsNotExist(err) {
			return core.Error{Kind: core.Conflict, Detail: "the working file is absent; choose Delete instead"}
		}
	}
	return g.Stage(ctx, []string{path})
}
func (g *LocalGit) WriteResolution(ctx context.Context, path, content string) error {
	if _, _, err := g.conflictSides(ctx, path); err != nil {
		return err
	}
	absolute, err := g.confinedFile(path, true)
	if err != nil {
		return err
	}
	data, readErr := os.ReadFile(absolute)
	if readErr == nil && (bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)) {
		return invalid(path + " is a binary conflict — take a whole side or keep the working file")
	}
	if os.IsNotExist(readErr) && content == "" {
		return invalid(path + " is absent from the working tree — take a side or delete it")
	}
	if err := os.WriteFile(absolute, []byte(content), 0666); err != nil {
		return core.Error{Kind: core.Internal, Detail: "write " + path + ": " + err.Error()}
	}
	return g.Stage(ctx, []string{path})
}
func (g *LocalGit) CompleteMerge(ctx context.Context, message *string) (MergeResult, error) {
	paths, err := g.ConflictedPaths(ctx)
	if err != nil {
		return MergeResult{}, err
	}
	if len(paths) > 0 {
		return MergeResult{}, core.Error{Kind: core.Conflict, Detail: "unresolved conflicts remain"}
	}
	op := g.OperationInProgress()
	if op == nil || *op == "merge" {
		if op == nil {
			out, err := g.raw(ctx, []string{"diff", "--cached", "--quiet"}, nil, nil, localWrite)
			if err != nil {
				return MergeResult{}, err
			}
			if out.code == 0 {
				return MergeResult{}, core.Error{Kind: core.Conflict, Detail: "no merge in progress and nothing staged — there is nothing to conclude"}
			}
		}
		args := []string{"commit", "--no-edit"}
		if message != nil && strings.TrimSpace(*message) != "" {
			args = []string{"commit", "-m", *message}
		}
		if _, err := g.Run(ctx, args); err != nil {
			return MergeResult{}, err
		}
	} else {
		verb := strings.ReplaceAll(*op, "_", "-")
		out, err := g.run(ctx, []string{verb, "--continue"}, nil, []string{"GIT_EDITOR=true"}, localWrite)
		if err != nil {
			conflicts, _ := g.ConflictedPaths(ctx)
			if len(conflicts) == 0 {
				return MergeResult{}, err
			}
		}
		_ = out
	}
	paths, err = g.ConflictedPaths(ctx)
	if err != nil {
		return MergeResult{}, err
	}
	if len(paths) > 0 {
		return g.mergeResult(ctx, "conflicts", nil, nil, paths)
	}
	if g.OperationInProgress() != nil {
		return g.mergeResult(ctx, "paused", nil, ptr("Rebase paused for editing. Amend the current commit, then continue."), nil)
	}
	sha, err := g.RevParse(ctx, "HEAD")
	if err != nil {
		return MergeResult{}, err
	}
	return g.mergeResult(ctx, "merged", &sha, nil, nil)
}
func (g *LocalGit) AbortMerge(ctx context.Context) (RepoStatus, error) {
	cleanup, cleanupContext, release, err := g.beginAbortCleanup(ctx)
	if err != nil {
		return RepoStatus{}, err
	}
	defer release()
	return cleanup.abortMerge(cleanupContext)
}

func (g *LocalGit) abortMerge(ctx context.Context) (RepoStatus, error) {
	op := g.OperationInProgress()
	if op != nil {
		verb := strings.ReplaceAll(*op, "_", "-")
		if _, err := g.Run(ctx, []string{verb, "--abort"}); err != nil {
			return RepoStatus{}, err
		}
	} else {
		directory := g.gitDir()
		if _, err := os.Stat(filepath.Join(directory, "SQUASH_MSG")); directory == "" || err != nil {
			return RepoStatus{}, core.Error{Kind: core.Conflict, Detail: "no merge in progress — nothing to abort"}
		}
		if _, err := g.Run(ctx, []string{"reset", "--merge"}); err != nil {
			return RepoStatus{}, err
		}
		_ = os.Remove(filepath.Join(directory, "SQUASH_MSG"))
		_ = os.Remove(filepath.Join(directory, "MERGE_MSG"))
	}
	return g.Status(ctx)
}
