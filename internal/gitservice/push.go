package gitservice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"otto/internal/core"
	"strings"
)

type PushTarget struct {
	Branch          string  `json:"branch"`
	SourceSHA       string  `json:"source_sha"`
	Remote          string  `json:"remote"`
	DestinationRef  string  `json:"destination_ref"`
	DestinationHash string  `json:"destination_hash"`
	RemoteSHA       *string `json:"remote_sha"`
}

func pushChanged() error {
	return core.Error{Kind: core.Conflict, Detail: "push target changed — refresh the repository and confirm the new source and destination"}
}
func (g *LocalGit) pushConfig(ctx context.Context, key string) (*string, error) {
	out, err := g.raw(ctx, []string{"config", "--get", key}, nil, nil, localRead)
	if err != nil {
		return nil, err
	}
	if out.code == 0 {
		value := strings.TrimSpace(string(out.stdout))
		return &value, nil
	}
	if out.code == 1 {
		return nil, nil
	}
	return nil, core.Error{Kind: core.Upstream, Detail: "cannot read push configuration: " + string(out.stderr)}
}
func (g *LocalGit) PushTarget(ctx context.Context) (PushTarget, error) {
	target, _, err := g.pushTargetWithURL(ctx)
	return target, err
}
func (g *LocalGit) pushTargetWithURL(ctx context.Context) (PushTarget, string, error) {
	var t PushTarget
	out, err := g.raw(ctx, []string{"config", "--get-regexp", `^url\..*\.(insteadof|pushinsteadof)$`}, nil, nil, localRead)
	if err != nil {
		return t, "", err
	}
	if out.code != 1 {
		return t, "", core.Error{Kind: core.Conflict, Detail: "force retry cannot pin a URL with Git URL rewriting configured — review and push with your Git client"}
	}
	t.Branch, err = g.CurrentBranch(ctx)
	if err != nil {
		return t, "", err
	}
	if t.Branch == "HEAD" {
		return t, "", core.Error{Kind: core.Conflict, Detail: "check out a branch before force pushing"}
	}
	sourceRef := "refs/heads/" + t.Branch
	sha, err := g.RunRead(ctx, []string{"rev-parse", "--verify", sourceRef})
	if err != nil {
		return t, "", err
	}
	t.SourceSHA = strings.TrimSpace(sha)
	keys := []string{"branch." + t.Branch + ".remote", "branch." + t.Branch + ".pushRemote", "remote.pushDefault", "push.default"}
	values := make([]*string, len(keys))
	for i, key := range keys {
		values[i], err = g.pushConfig(ctx, key)
		if err != nil {
			return t, "", err
		}
	}
	upstream := values[0]
	t.Remote = "origin"
	for _, value := range []*string{values[1], values[2], upstream} {
		if value != nil {
			t.Remote = *value
			break
		}
	}
	mode := "simple"
	if values[3] != nil {
		mode = *values[3]
	}
	push, err := g.pushConfig(ctx, "remote."+t.Remote+".push")
	if err != nil {
		return t, "", err
	}
	mirror, err := g.pushConfig(ctx, "remote."+t.Remote+".mirror")
	if err != nil {
		return t, "", err
	}
	if push != nil || (mode != "simple" && mode != "current" && mode != "upstream") || (mirror != nil && *mirror != "false") {
		return t, "", core.Error{Kind: core.Conflict, Detail: "force retry requires a single branch push destination; review the remote push configuration"}
	}
	merge, err := g.pushConfig(ctx, "branch."+t.Branch+".merge")
	if err != nil {
		return t, "", err
	}
	t.DestinationRef = sourceRef
	if mode == "upstream" {
		if upstream == nil || *upstream != t.Remote || merge == nil {
			return t, "", pushChanged()
		}
		t.DestinationRef = *merge
	} else if mode == "simple" && upstream != nil && *upstream == t.Remote && merge != nil && *merge != sourceRef {
		return t, "", pushChanged()
	}
	if !strings.HasPrefix(t.DestinationRef, "refs/heads/") {
		return t, "", pushChanged()
	}
	if _, err = g.RunRead(ctx, []string{"check-ref-format", t.DestinationRef}); err != nil {
		return t, "", err
	}
	urls, err := g.RunRead(ctx, []string{"remote", "get-url", "--push", "--all", t.Remote})
	if err != nil {
		return t, "", err
	}
	list := []string{}
	for _, line := range strings.Split(urls, "\n") {
		if line != "" {
			list = append(list, line)
		}
	}
	if len(list) != 1 {
		return t, "", core.Error{Kind: core.Conflict, Detail: "force retry requires exactly one push URL"}
	}
	url := list[0]
	hash := sha256.Sum256([]byte(url))
	t.DestinationHash = hex.EncodeToString(hash[:])
	mappings, err := g.raw(ctx, []string{"config", "--get-all", "remote." + t.Remote + ".fetch"}, nil, nil, localRead)
	if err != nil {
		return t, "", err
	}
	tracking := ""
	if mappings.code == 0 {
		for _, line := range strings.Split(string(mappings.stdout), "\n") {
			src, dst, ok := strings.Cut(strings.TrimLeft(line, "+"), ":")
			if !ok {
				continue
			}
			if src == t.DestinationRef {
				tracking = dst
				break
			}
			sp, ss, sourceStar := strings.Cut(src, "*")
			dp, ds, destStar := strings.Cut(dst, "*")
			if sourceStar && destStar {
				if rest, ok := strings.CutPrefix(t.DestinationRef, sp); ok {
					if middle, ok := strings.CutSuffix(rest, ss); ok {
						tracking = dp + middle + ds
						break
					}
				}
			}
		}
	}
	if tracking != "" {
		remote, err := g.raw(ctx, []string{"rev-parse", "-q", "--verify", tracking}, nil, nil, localRead)
		if err != nil {
			return t, "", err
		}
		if remote.code == 0 {
			value := strings.TrimSpace(string(remote.stdout))
			t.RemoteSHA = &value
		}
	}
	return t, url, nil
}
func (g *LocalGit) ForcePushArgs(ctx context.Context, expected PushTarget) ([]string, error) {
	fresh, url, err := g.pushTargetWithURL(ctx)
	if err != nil || fresh.Branch != expected.Branch || fresh.SourceSHA != expected.SourceSHA || fresh.Remote != expected.Remote || fresh.DestinationRef != expected.DestinationRef || fresh.DestinationHash != expected.DestinationHash || !sameOptionalString(fresh.RemoteSHA, expected.RemoteSHA) {
		return nil, pushChanged()
	}
	if fresh.RemoteSHA == nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "fetch and review the destination branch before force pushing"}
	}
	reflog, err := g.RunRead(ctx, []string{"reflog", "show", "-n", "256", "--format=%H", "refs/heads/" + fresh.Branch})
	if err != nil {
		return nil, err
	}
	args := append([]string{"rev-list", "--max-count=1", *fresh.RemoteSHA, "--not", fresh.SourceSHA}, strings.Fields(reflog)...)
	missing, err := g.RunRead(ctx, args)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(missing) != "" {
		return nil, core.Error{Kind: core.Conflict, Detail: "force push refused: the fetched remote commits were never integrated into this branch — review and integrate them first"}
	}
	return []string{"push", "--no-follow-tags", "--no-mirror", "--recurse-submodules=no", "--force-with-lease=" + fresh.DestinationRef + ":" + *fresh.RemoteSHA, "--", url, fresh.SourceSHA + ":" + fresh.DestinationRef}, nil
}
func sameOptionalString(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func (g *LocalGit) PushConfirmed(ctx context.Context, expected PushTarget, credential *TransportCredential) error {
	args, err := g.ForcePushArgs(ctx, expected)
	if err != nil {
		return err
	}
	out, err := g.remoteRaw(ctx, args, credential)
	if err != nil {
		return err
	}
	if out.code != 0 {
		return pushError(out)
	}
	return nil
}
func (g *LocalGit) PushRevision(ctx context.Context, revision, branch string, credential *TransportCredential) error {
	if len(revision) != 40 && len(revision) != 64 {
		return invalid("publication requires a full commit ID")
	}
	if _, err := hex.DecodeString(revision); err != nil {
		return invalid("publication requires a full commit ID")
	}
	destination := "refs/heads/" + branch
	if _, err := g.RunRead(ctx, []string{"check-ref-format", destination}); err != nil {
		return err
	}
	out, err := g.remoteRaw(ctx, []string{"push", "--no-follow-tags", "--no-mirror", "--recurse-submodules=no", "--", "origin", revision + ":" + destination}, credential)
	if err != nil {
		return err
	}
	if out.code != 0 {
		return pushError(out)
	}
	return nil
}
func (g *LocalGit) PushWith(ctx context.Context, branch *string, force bool, credential *TransportCredential) (string, error) {
	if branch != nil {
		if err := guardRef(*branch); err != nil {
			return "", err
		}
	}
	if force {
		value := ""
		if branch != nil {
			value = *branch
		} else {
			var err error
			value, err = g.CurrentBranch(ctx)
			if err != nil {
				return "", err
			}
		}
		if value == "HEAD" {
			return "", core.Error{Kind: core.Conflict, Detail: "HEAD is detached — check out a branch before force pushing"}
		}
	}
	args := []string{"push"}
	if force {
		args = append(args, "--force-with-lease", "--force-if-includes")
	}
	if branch != nil {
		full := "refs/heads/" + *branch
		upstream, err := g.raw(ctx, []string{"rev-parse", "-q", "--verify", full + "@{upstream}"}, nil, nil, localRead)
		if err == nil && upstream.code != 0 {
			exists, e := g.raw(ctx, []string{"show-ref", "--verify", "--quiet", full}, nil, nil, localRead)
			if e == nil && exists.code == 0 {
				args = append(args, "--set-upstream")
			}
		}
		args = append(args, "origin", full)
	}
	out, err := g.remoteRaw(ctx, args, credential)
	if err != nil {
		return "", err
	}
	if out.code == 0 {
		return combinedOutput(out), nil
	}
	if strings.Contains(string(out.stderr), "has no upstream branch") || strings.Contains(string(out.stderr), "--set-upstream") {
		var b string
		if branch != nil {
			b = *branch
		} else {
			b, err = g.CurrentBranch(g.lifecycle)
			if err != nil {
				return "", err
			}
		}
		retry := []string{"push"}
		if force {
			retry = append(retry, "--force-with-lease", "--force-if-includes")
		}
		retry = append(retry, "--set-upstream", "origin", b)
		out, err = g.remoteRaw(ctx, retry, credential)
		if err != nil {
			return "", err
		}
		if out.code == 0 {
			return combinedOutput(out), nil
		}
	}
	return "", pushError(out)
}
func pushError(out commandResult) error {
	for _, line := range strings.Split(string(out.stderr), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "! [rejected]") {
			continue
		}
		if strings.Contains(line, "(stale info)") || strings.Contains(line, "(remote ref updated since checkout)") {
			return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%s since you last fetched and integrated it — fetch, review the new commits, then try again (%s)", PushLeaseRefused, line)}
		}
		if strings.Contains(line, "(fetch first)") || strings.Contains(line, "(non-fast-forward)") {
			return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%s — pull to bring them in, then push again (%s)", PushRejected, line)}
		}
	}
	return classifyError(string(out.stderr), string(out.stdout), out.code)
}
