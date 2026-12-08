package gitservice

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/core"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type MovedToUpstream struct {
	Backup   string
	AlsoKept *string
}

func IsSyncableBranchName(name string) bool {
	if name == "" || name == "@" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.HasPrefix(name, "refs/") {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(":^~?*[\\+", r) {
			return false
		}
	}
	return true
}

func BackupBranchName(branch, day, tip string) string {
	short := tip
	if len(short) > 10 {
		short = short[:10]
	}
	return fmt.Sprintf("otto-backup/%s-%s-%s", branch, day, short)
}

func (g *LocalGit) keepBackupAt(ctx context.Context, name, at string) (bool, error) {
	full := "refs/heads/" + name
	if _, err := g.Run(ctx, []string{"update-ref", full, at, ""}); err == nil {
		return true, nil
	}
	cur, err := g.Run(ctx, []string{"rev-parse", "--verify", "--quiet", full})
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(cur) != at {
		return false, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%s already exists at another commit — nothing was changed", name)}
	}
	return false, nil
}

func (g *LocalGit) dropBackupIfCreated(ctx context.Context, name, tip string, created bool) {
	if created {
		_, _ = g.Run(ctx, []string{"update-ref", "-d", "refs/heads/" + name, tip})
	}
}

func (g *LocalGit) MoveToUpstream(ctx context.Context, branch string, ahead uint32) (MovedToUpstream, error) {
	if !IsSyncableBranchName(branch) {
		return MovedToUpstream{}, invalid(fmt.Sprintf("not a branch name: %q", branch))
	}
	current, err := g.CurrentBranch(ctx)
	if err != nil {
		return MovedToUpstream{}, err
	}
	if current != branch {
		return MovedToUpstream{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%s is not the checked-out branch — check it out first", branch)}
	}
	local := "refs/heads/" + branch
	tipOut, err := g.Run(ctx, []string{"rev-parse", "--verify", "--quiet", local})
	if err != nil {
		return MovedToUpstream{}, err
	}
	tip := strings.TrimSpace(tipOut)
	noUpstream := func() error {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%s has no upstream branch to update to", branch)}
	}
	upstreamRefOut, err := g.Run(ctx, []string{"for-each-ref", "--format=%(upstream)", local})
	if err != nil {
		return MovedToUpstream{}, err
	}
	upstreamRef := strings.TrimSpace(upstreamRefOut)
	if upstreamRef == "" {
		return MovedToUpstream{}, noUpstream()
	}
	upstreamOut, err := g.Run(ctx, []string{"rev-parse", "--verify", "--quiet", upstreamRef + "^{commit}"})
	if err != nil {
		return MovedToUpstream{}, noUpstream()
	}
	upstream := strings.TrimSpace(upstreamOut)
	countOut, err := g.Run(ctx, []string{"rev-list", "--count", upstream + ".." + tip})
	if err != nil {
		return MovedToUpstream{}, err
	}
	nowCount, err := strconv.ParseUint(strings.TrimSpace(countOut), 10, 32)
	if err != nil {
		return MovedToUpstream{}, core.Error{Kind: core.Internal, Detail: "rev-list --count: not a number"}
	}
	if uint32(nowCount) != ahead {
		return MovedToUpstream{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%s changed — re-check: it now has %d commit(s) the pull request doesn't (you confirmed %d)", branch, nowCount, ahead)}
	}
	day := time.Now().Format("20060102")
	backup := BackupBranchName(branch, day, tip)
	created, err := g.keepBackupAt(ctx, backup, tip)
	if err != nil {
		return MovedToUpstream{}, err
	}
	headOut, err := g.Run(ctx, []string{"rev-parse", "--verify", "--quiet", "HEAD^{commit}"})
	if err != nil {
		g.dropBackupIfCreated(ctx, backup, tip, created)
		return MovedToUpstream{}, err
	}
	if strings.TrimSpace(headOut) != tip {
		g.dropBackupIfCreated(ctx, backup, tip, created)
		return MovedToUpstream{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%s changed — re-check: a commit landed on it while it was being updated; nothing was changed", branch)}
	}
	if _, err := g.Run(ctx, []string{"reset", "--keep", upstream}); err != nil {
		g.dropBackupIfCreated(ctx, backup, tip, created)
		var ce core.Error
		if errors.As(err, &ce) && ce.Kind == core.Upstream {
			return MovedToUpstream{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("your uncommitted changes would be overwritten — commit or stash them first (%s)", ce.Detail)}
		}
		return MovedToUpstream{}, err
	}
	var alsoKept *string
	if origOut, err := g.Run(ctx, []string{"rev-parse", "--verify", "--quiet", "ORIG_HEAD^{commit}"}); err == nil {
		orig := strings.TrimSpace(origOut)
		if orig != "" && orig != tip {
			name := BackupBranchName(branch, day, orig)
			if _, keepErr := g.keepBackupAt(ctx, name, orig); keepErr == nil {
				alsoKept = &name
			}
		}
	}
	return MovedToUpstream{Backup: backup, AlsoKept: alsoKept}, nil
}
