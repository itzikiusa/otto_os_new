package gitservice

import (
	"context"
	"fmt"
	"os"
	"otto/internal/core"
	"strings"
	"sync"
)

type ResolvedBase struct{ DiffRef, Branch string }

func (g *LocalGit) RunAutomation(ctx context.Context, args []string, isRemote bool) (string, error) {
	class := localWrite
	if isRemote {
		class = remote
	}
	out, err := g.run(ctx, args, nil, []string{"GIT_EDITOR=true", "GIT_SSH_COMMAND=ssh -o BatchMode=yes"}, class)
	return lossyUTF8(out.stdout), err
}
func (g *LocalGit) ChangedFiles(ctx context.Context, base string) ([]string, error) {
	if err := guardRef(base); err != nil {
		return nil, err
	}
	text, err := g.RunRead(ctx, []string{"diff", "--no-ext-diff", "--name-only", "-z", "--end-of-options", base + "...HEAD", "--"})
	if err != nil {
		return nil, err
	}
	files := []string{}
	for _, path := range strings.Split(text, "\x00") {
		if path != "" {
			files = append(files, path)
		}
	}
	return files, nil
}
func (g *LocalGit) BranchExists(ctx context.Context, branch string) bool {
	if guardRef(branch) != nil {
		return false
	}
	out, err := g.raw(ctx, []string{"rev-parse", "--verify", "--quiet", "refs/heads/" + branch}, nil, nil, localRead)
	return err == nil && out.code == 0
}
func (g *LocalGit) OriginBranchExists(ctx context.Context, branch string) bool {
	if guardRef(branch) != nil {
		return false
	}
	out, err := g.raw(ctx, []string{"rev-parse", "--verify", "--quiet", "refs/remotes/origin/" + branch}, nil, nil, localRead)
	return err == nil && out.code == 0
}
func (g *LocalGit) ResolveBase(ctx context.Context, want *string) (ResolvedBase, error) {
	candidates := []ResolvedBase{}
	if want != nil && strings.TrimSpace(*want) != "" {
		wanted := strings.TrimSpace(*want)
		logical := wanted
		for strings.HasPrefix(logical, "origin/") {
			logical = strings.TrimPrefix(logical, "origin/")
		}
		candidates = append(candidates, ResolvedBase{wanted, logical})
		if !strings.HasPrefix(wanted, "origin/") {
			candidates = append(candidates, ResolvedBase{"origin/" + wanted, logical})
		}
	}
	if branch := g.DefaultBranch(ctx); branch != nil {
		candidates = append(candidates, ResolvedBase{*branch, *branch}, ResolvedBase{"origin/" + *branch, *branch})
	}
	head, _ := g.RevParse(ctx, "HEAD")
	tried := []string{}
	seen := map[string]bool{}
	var equal *ResolvedBase
	for _, candidate := range candidates {
		if seen[candidate.DiffRef] {
			continue
		}
		seen[candidate.DiffRef] = true
		out, err := g.raw(ctx, []string{"rev-parse", "--verify", "--quiet", "--end-of-options", candidate.DiffRef + "^{commit}"}, nil, nil, localRead)
		if err == nil && out.code == 0 {
			resolved, _ := g.RevParse(ctx, candidate.DiffRef)
			if head == "" || resolved == "" || resolved != head {
				return candidate, nil
			}
			if equal == nil {
				copy := candidate
				equal = &copy
			}
		}
		tried = append(tried, candidate.DiffRef)
	}
	if equal != nil {
		return *equal, nil
	}
	detail := strings.Join(tried, ", ")
	if len(tried) == 0 {
		detail = "nothing — repository has no branches"
	}
	return ResolvedBase{}, invalid("no base branch resolved (tried: " + detail + ")")
}
func rawDiffArguments(extra ...string) []string {
	args := []string{"-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/", "--submodule=short", "--ignore-submodules=dirty"}
	return append(args, extra...)
}
func (g *LocalGit) forkPoint(ctx context.Context, base string) string {
	out, err := g.RunRead(ctx, []string{"merge-base", "--end-of-options", base, "HEAD"})
	oid := strings.TrimSpace(out)
	if err == nil && fullOID(oid) {
		return oid
	}
	return base
}
func fullOID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
func (g *LocalGit) DiffTextAgainst(ctx context.Context, base string) (string, error) {
	if err := guardRef(base); err != nil {
		return "", err
	}
	from := g.forkPoint(ctx, base)
	return g.RunRead(ctx, rawDiffArguments("-M", "--end-of-options", from, "--"))
}
func (g *LocalGit) WorkingDiffText(ctx context.Context) (string, error) {
	return g.RunRead(ctx, rawDiffArguments("-M"))
}
func (g *LocalGit) DiffTextCapped(ctx context.Context, base *string, maximum int) (string, bool, error) {
	args := rawDiffArguments("-M")
	if base != nil {
		if err := guardRef(*base); err != nil {
			return "", false, err
		}
		args = append(args, "--end-of-options", g.forkPoint(ctx, *base), "--")
	}
	return g.rawDiffCapped(ctx, args, maximum)
}
func (g *LocalGit) StagedDiffTextCapped(ctx context.Context, maximum int) (string, bool, error) {
	return g.rawDiffCapped(ctx, rawDiffArguments("-M", "--cached"), maximum)
}
func (g *LocalGit) rawDiffCapped(ctx context.Context, args []string, maximum int) (string, bool, error) {
	if maximum < 0 {
		return "", false, invalid("diff byte cap must not be negative")
	}
	maximum = min(maximum, g.options.StdoutLimit)
	out, err := g.capture(ctx, args, nil, nil, localRead, maximum, true, nil)
	if err == nil && out.code != 0 {
		err = classifyError(lossyUTF8(out.stderr), lossyUTF8(out.stdout), out.code)
	}
	return lossyUTF8(out.stdout), out.cut, err
}

const UntrackedOmittedMarker = "(diff omitted: "
const ReviewUntrackedFileCap = 1 << 20

func (g *LocalGit) ReviewDiffText(ctx context.Context, base string) (string, error) {
	out, err := g.DiffTextAgainst(ctx, base)
	if err != nil {
		return "", err
	}
	files, err := g.untracked(ctx, DiffOptions{})
	if err != nil {
		return "", err
	}
	take := files[:min(2000, len(files))]
	type omittedFile struct{ path, why string }
	omitted := []omittedFile{}
	consumed := 0
	for start := 0; start < len(take); start += 4 {
		chunk := take[start:min(start+4, len(take))]
		results := make([]commandResult, len(chunk))
		failures := make([]error, len(chunk))
		var jobs sync.WaitGroup
		for i, path := range chunk {
			jobs.Add(1)
			go func(i int, path string) {
				defer jobs.Done()
				results[i], failures[i] = g.capture(ctx, append([]string{"--literal-pathspecs"}, rawDiffArguments("-U3", "--no-index", "--", os.DevNull, path)...), nil, nil, localRead, min(ReviewUntrackedFileCap+1, g.options.StdoutLimit), true, nil)
			}(i, path)
		}
		jobs.Wait()
		exhausted := false
		for i, path := range chunk {
			consumed++
			remaining := max(0, (8<<20)-len(out))
			if remaining == 0 {
				omitted = append(omitted, omittedFile{path, "review size cap reached"})
				exhausted = true
				break
			}
			if failures[i] != nil {
				return "", failures[i]
			}
			patch := lossyUTF8(results[i].stdout)
			cap := min(remaining, ReviewUntrackedFileCap)
			clipped := len(patch) > cap
			if clipped {
				end := cap
				for end > 0 && (patch[end]&0xc0) == 0x80 {
					end--
				}
				if newline := strings.LastIndexByte(patch[:end], '\n'); newline >= 0 {
					end = newline + 1
				} else {
					end = 0
				}
				patch = patch[:end]
			}
			if patch != "" {
				if out != "" && !strings.HasSuffix(out, "\n") {
					out += "\n"
				}
				out += patch
			}
			if clipped {
				if out != "" && !strings.HasSuffix(out, "\n") {
					out += "\n"
				}
				out += fmt.Sprintf("%suntracked file clipped at the review size cap — read %s on disk)\n", UntrackedOmittedMarker, path)
			}
		}
		if exhausted {
			break
		}
	}
	for _, path := range take[consumed:] {
		omitted = append(omitted, omittedFile{path, "review size cap reached"})
	}
	for _, path := range files[len(take):] {
		omitted = append(omitted, omittedFile{path, "too many untracked files"})
	}
	if len(omitted) > 0 && out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	for _, item := range omitted[:min(200, len(omitted))] {
		out += fmt.Sprintf("--- a/%s\n+++ b/%s\n%s%s — read the file on disk)\n", item.path, item.path, UntrackedOmittedMarker, item.why)
	}
	if len(omitted) > 200 {
		out += fmt.Sprintf("%s%d more untracked files not shown — review size cap reached)\n", UntrackedOmittedMarker, len(omitted)-200)
	}
	return out, nil
}

// CommitAllIfDirty is for a dedicated automation worktree, never a user's main
// checkout. Launcher configuration and environment files are not swept into it.
func (g *LocalGit) CommitAllIfDirty(ctx context.Context, message string) (*string, error) {
	args := []string{"add", "-A", "--", ".", ":(exclude).mcp.json", ":(exclude).agents/mcp_config.json", ":(exclude).grok/config.toml", ":(exclude).env", ":(exclude).env.*", ":(exclude,glob)**/.DS_Store"}
	if _, err := g.Run(ctx, args); err != nil {
		return nil, err
	}
	staged, err := g.Run(ctx, []string{"diff", "--cached", "--name-only"})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(staged) == "" {
		return nil, nil
	}
	sha, err := g.Commit(ctx, message, false)
	if err != nil {
		return nil, err
	}
	return &sha, nil
}
func PRReviewRef(number uint64, head *string) string {
	base := fmt.Sprintf("refs/otto/pr-review/%d", number)
	if head == nil {
		return base
	}
	var short strings.Builder
	for _, c := range *head {
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' {
			short.WriteRune(c)
			if short.Len() >= 12 {
				break
			}
		}
	}
	if short.Len() > 0 {
		return base + "-" + asciiLower(short.String())
	}
	return base
}
func (g *LocalGit) DeletePRReviewRef(ctx context.Context, name string) error {
	if !strings.HasPrefix(name, "refs/otto/pr-review/") || strings.Contains(name, "..") {
		return invalid("not a PR review ref: " + name)
	}
	if err := guardRef(name); err != nil {
		return err
	}
	_, err := g.Run(ctx, []string{"update-ref", "-d", name})
	return err
}
func isMissingRemoteRef(stderr string) bool {
	lower := asciiLower(stderr)
	return strings.Contains(lower, "couldn't find remote ref") || strings.Contains(lower, "could not find remote ref")
}
func (g *LocalGit) FetchPRHead(ctx context.Context, number uint64, head *string, credential *TransportCredential) (string, error) {
	if head != nil {
		head = trimRefOption(*head)
		if head != nil {
			if err := guardRef(*head); err != nil {
				return "", err
			}
		}
	}
	local := PRReviewRef(number, head)
	var last error
	for _, remoteRef := range []string{fmt.Sprintf("refs/pull/%d/head", number), fmt.Sprintf("refs/merge-requests/%d/head", number)} {
		out, err := g.remoteRaw(ctx, []string{"fetch", "--no-tags", "origin", "+" + remoteRef + ":" + local}, credential)
		if err != nil {
			last = err
			continue
		}
		if out.code == 0 {
			return local, nil
		}
		if !isMissingRemoteRef(lossyUTF8(out.stderr)) {
			last = classifyError(lossyUTF8(out.stderr), lossyUTF8(out.stdout), out.code)
		}
	}
	if head != nil {
		out, err := g.Run(ctx, []string{"rev-parse", "--verify", "--quiet", *head + "^{commit}"})
		if err == nil {
			return strings.TrimSpace(out), nil
		}
	}
	if last != nil {
		return "", last
	}
	return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("could not fetch the head of PR #%d (no pull/merge-request ref and the head commit is not local)", number)}
}
func trimRefOption(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}
