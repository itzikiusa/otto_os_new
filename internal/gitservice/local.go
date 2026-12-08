package gitservice

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const UntrackedRowCap = 5000

func (g *LocalGit) Status(ctx context.Context) (RepoStatus, error) {
	if read := g.options.InstalledStatusRead; read != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.StdoutLimit == StdoutCeiling && !g.largeIndexAcceleration(ctx) {
		attempt, cancel := context.WithTimeout(ctx, g.options.LocalTimeout)
		status, ok := read(attempt, g.path)
		cancel()
		if ok {
			return status, nil
		}
	}
	return g.status(ctx, UntrackedRowCap, false)
}
func (g *LocalGit) StatusFull(ctx context.Context) (RepoStatus, error) {
	return g.status(ctx, int(^uint(0)>>1), false)
}
func (g *LocalGit) status(ctx context.Context, cap int, trackedOnly bool) (RepoStatus, error) {
	args := []string{"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--ignore-submodules=dirty"}
	if trackedOnly {
		args[4] = "--untracked-files=no"
	}
	if g.largeIndexAcceleration(ctx) {
		args = append([]string{"-c", "core.untrackedCache=true", "-c", "core.fsmonitor=true"}, args...)
	}
	text, err := g.RunRead(ctx, args)
	if err != nil {
		return RepoStatus{}, err
	}
	result := ParseStatus(text, cap)
	result.OpInProgress = g.OperationInProgress()
	return result, nil
}
func ParseStatus(text string, cap int) RepoStatus {
	result := RepoStatus{Changes: []FileChange{}}
	nul := strings.ContainsRune(text, 0)
	separator := "\n"
	if nul {
		separator = "\x00"
	}
	records := strings.Split(text, separator)
	untracked := uint32(0)
	for i := 0; i < len(records); i++ {
		record := records[i]
		if record == "" {
			continue
		}
		if value, ok := strings.CutPrefix(record, "# branch.head "); ok {
			result.Branch = value
			continue
		}
		if value, ok := strings.CutPrefix(record, "# branch.upstream "); ok {
			result.Upstream = ptr(value)
			continue
		}
		if value, ok := strings.CutPrefix(record, "# branch.ab "); ok {
			for _, field := range strings.Fields(value) {
				if strings.HasPrefix(field, "+") {
					value, _ := strconv.ParseUint(field[1:], 10, 32)
					result.Ahead = uint32(value)
				}
				if strings.HasPrefix(field, "-") {
					value, _ := strconv.ParseUint(field[1:], 10, 32)
					result.Behind = uint32(value)
				}
			}
			continue
		}
		var change FileChange
		switch record[0] {
		case '?':
			untracked++
			if uint64(untracked) > uint64(cap) {
				continue
			}
			change = FileChange{Path: strings.TrimPrefix(record, "? "), Kind: "untracked", Unstaged: true}
		case 'u':
			fields := strings.SplitN(record, " ", 11)
			if len(fields) != 11 {
				continue
			}
			change = FileChange{Path: fields[10], Kind: "conflicted", Unstaged: true}
		case '1':
			fields := strings.SplitN(record, " ", 9)
			if len(fields) != 9 {
				continue
			}
			change = changeXY(fields[1], fields[8], nil)
		case '2':
			fields := strings.SplitN(record, " ", 10)
			if len(fields) != 10 {
				continue
			}
			path := fields[9]
			var original *string
			if nul && i+1 < len(records) {
				i++
				original = ptr(records[i])
			} else if pathValue, old, ok := strings.Cut(path, "\t"); ok {
				path = pathValue
				original = ptr(old)
			}
			change = changeXY(fields[1], path, original)
		default:
			continue
		}
		result.Changes = append(result.Changes, change)
	}
	if uint64(untracked) > uint64(cap) {
		result.UntrackedTruncated = true
		result.UntrackedTotal = &untracked
	}
	return result
}
func changeXY(xy, path string, original *string) FileChange {
	x, y := byte('.'), byte('.')
	if len(xy) > 0 {
		x = xy[0]
	}
	if len(xy) > 1 {
		y = xy[1]
	}
	kind := "modified"
	switch {
	case x == 'R' || y == 'R':
		kind = "renamed"
	case x == 'A' || y == 'A' || x == 'C' || y == 'C':
		kind = "added"
	case x == 'D' || y == 'D':
		kind = "deleted"
	}
	return FileChange{Path: path, OrigPath: original, Kind: kind, Staged: x != '.' && x != ' ', Unstaged: y != '.' && y != ' '}
}
func (g *LocalGit) gitDir() string {
	dot := filepath.Join(g.path, ".git")
	info, err := os.Stat(dot)
	if err == nil && info.IsDir() {
		return dot
	}
	if data, err := os.ReadFile(dot); err == nil {
		if target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:"); ok {
			target = strings.TrimSpace(target)
			if !filepath.IsAbs(target) {
				target = filepath.Join(g.path, target)
			}
			return target
		}
	}
	return ""
}
func (g *LocalGit) OperationInProgress() *string {
	gitDir := g.gitDir()
	if gitDir == "" {
		return nil
	}
	for _, row := range [][2]string{{"rebase-merge", "rebase"}, {"rebase-apply", "rebase"}, {"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry_pick"}, {"REVERT_HEAD", "revert"}} {
		if _, err := os.Stat(filepath.Join(gitDir, row[0])); err == nil {
			return ptr(row[1])
		}
	}
	return nil
}
func (g *LocalGit) Branches(ctx context.Context) ([]BranchInfo, error) {
	text, err := g.RunRead(ctx, []string{"branch", "--format=%(refname:lstrip=2)%09%(upstream:short)%09%(HEAD)"})
	if err != nil {
		return nil, err
	}
	branches := []BranchInfo{}
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		branch := BranchInfo{Name: parts[0], IsCurrent: strings.TrimSpace(parts[2]) == "*"}
		if parts[1] != "" {
			branch.Upstream = ptr(parts[1])
		}
		branches = append(branches, branch)
	}
	return branches, nil
}
func (g *LocalGit) CurrentBranch(ctx context.Context) (string, error) {
	if out, err := g.RunRead(ctx, []string{"symbolic-ref", "-q", "--short", "HEAD"}); err == nil && strings.TrimSpace(out) != "" {
		return strings.TrimSpace(out), nil
	}
	out, err := g.RunRead(ctx, []string{"rev-parse", "--abbrev-ref", "HEAD"})
	return strings.TrimSpace(out), err
}
func (g *LocalGit) RevParse(ctx context.Context, reference string) (string, error) {
	if err := guardRef(reference); err != nil {
		return "", err
	}
	out, err := g.RunRead(ctx, []string{"rev-parse", reference})
	return strings.TrimSpace(out), err
}
func (g *LocalGit) HeadExists(ctx context.Context) bool {
	out, err := g.raw(ctx, []string{"rev-parse", "-q", "--verify", "HEAD^{commit}"}, nil, nil, localRead)
	return err == nil && out.code == 0
}
func (g *LocalGit) paths(ctx context.Context, args, paths []string) error {
	var stdin bytes.Buffer
	for _, path := range paths {
		if err := guardPath(path); err != nil {
			return err
		}
		stdin.WriteString(path)
		stdin.WriteByte(0)
	}
	argv := []string{"--literal-pathspecs"}
	argv = append(argv, args...)
	argv = append(argv, "--pathspec-from-file=-", "--pathspec-file-nul")
	return g.locked(ctx, argv, stdin.Bytes())
}
func (g *LocalGit) locked(ctx context.Context, args []string, stdin []byte) error {
	for attempt := 1; attempt <= 3; attempt++ {
		out, err := g.raw(ctx, args, stdin, nil, localWrite)
		if err != nil {
			return err
		}
		if out.code == 0 {
			return nil
		}
		if attempt < 3 && strings.Contains(string(out.stderr), "index.lock") {
			timer := time.NewTimer(time.Duration(300*attempt) * time.Millisecond)
			select {
			case <-timer.C:
			case <-g.lifecycle.Done():
				timer.Stop()
				return g.lifecycle.Err()
			}
			continue
		}
		return classifyError(string(out.stderr), string(out.stdout), out.code)
	}
	panic("unreachable index retry")
}
func (g *LocalGit) Stage(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return invalid("no paths to stage")
	}
	for _, path := range paths {
		if err := guardPath(path); err != nil {
			return err
		}
	}
	if worker := g.options.InstalledStage; worker != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.LocalTimeout == 30*time.Second && g.options.StdoutLimit == StdoutCeiling {
		if dispatched, err := worker(ctx, g, paths); dispatched {
			return err
		}
	}
	return g.paths(ctx, []string{"add"}, paths)
}
func (g *LocalGit) Unstage(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return invalid("no paths to unstage")
	}
	for _, path := range paths {
		if err := guardPath(path); err != nil {
			return err
		}
	}
	expanded := append([]string(nil), paths...)
	wanted := map[string]bool{}
	for _, path := range paths {
		wanted[path] = true
	}
	status, err := g.status(ctx, UntrackedRowCap, true)
	if err != nil {
		return err
	}
	for _, change := range status.Changes {
		if change.Kind == "renamed" && wanted[change.Path] && change.OrigPath != nil {
			expanded = append(expanded, *change.OrigPath)
		}
	}
	sort.Strings(expanded)
	expanded = deduplicate(expanded)
	args := []string{"restore", "--staged"}
	if !g.HeadExists(ctx) {
		args = []string{"reset", "-q"}
	} else if worker := g.options.InstalledUnstage; worker != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.LocalTimeout == 30*time.Second && g.options.StdoutLimit == StdoutCeiling {
		if dispatched, err := worker(ctx, g, expanded); dispatched {
			return err
		}
	}
	return g.paths(ctx, args, expanded)
}
func deduplicate(values []string) []string {
	if len(values) == 0 {
		return values
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}
func (g *LocalGit) Commit(ctx context.Context, message string, amend bool) (string, error) {
	args := []string{"commit"}
	if strings.TrimSpace(message) == "" {
		if !amend {
			return "", invalid("empty commit message")
		}
		args = append(args, "--amend", "--no-edit")
	} else {
		args = append(args, "-m", message)
		if amend {
			args = append(args, "--amend")
		}
	}
	if err := g.locked(ctx, args, nil); err != nil {
		return "", err
	}
	return g.RevParse(ctx, "HEAD")
}
func (g *LocalGit) Checkout(ctx context.Context, branch string, create bool) error {
	if err := guardRef(branch); err != nil {
		return err
	}
	if !create && g.options.InstalledCheckout != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.LocalTimeout == 30*time.Second && g.options.StdoutLimit == StdoutCeiling {
		if dispatched, err := g.options.InstalledCheckout(ctx, g, branch); dispatched {
			return err
		}
	}
	return g.checkoutStock(ctx, branch, create)
}
func (g *LocalGit) checkoutStock(ctx context.Context, branch string, create bool) error {
	if err := guardRef(branch); err != nil {
		return err
	}
	args := []string{"checkout", "--end-of-options", branch, "--"}
	if create {
		args = []string{"checkout", "-b", branch}
		out, err := g.raw(ctx, []string{"rev-parse", "-q", "--verify", "refs/remotes/origin/" + branch + "^{commit}"}, nil, nil, localRead)
		if err == nil && out.code == 0 {
			args = append(args, "--track", "origin/"+branch)
		}
	}
	_, err := g.Run(ctx, args)
	return err
}
func (g *LocalGit) CommitSigned(ctx context.Context, message string, amend bool, sign *bool) (string, error) {
	if strings.TrimSpace(message) == "" && !amend {
		return "", invalid("empty commit message")
	}
	if (sign == nil || !*sign) && g.canUseInstalledCommit() {
		if sha, dispatched, err := g.options.InstalledCommit(ctx, g, InstalledCommitReq{Message: message, Amend: amend, Sign: sign}); dispatched {
			return sha, err
		}
	}
	args := []string{"commit"}
	if strings.TrimSpace(message) == "" {
		args = append(args, "--amend", "--no-edit")
	} else {
		args = append(args, "-m", message)
		if amend {
			args = append(args, "--amend")
		}
	}
	if sign != nil {
		if *sign {
			args = append(args, "-S")
		} else {
			args = append(args, "--no-gpg-sign")
		}
	}
	if err := g.locked(ctx, args, nil); err != nil {
		return "", err
	}
	return g.RevParse(ctx, "HEAD")
}
