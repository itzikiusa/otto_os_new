package gitservice

import (
	"context"
	"fmt"
	"otto/internal/core"
	"strconv"
	"strings"
)

type RebasePreview struct {
	Commits uint64 `json:"commits"`
	OntoSHA string `json:"onto_sha"`
}
type CommitConfig struct {
	GPGSign    bool    `json:"gpgsign"`
	Format     *string `json:"format"`
	SigningKey *string `json:"signing_key"`
}

func (g *LocalGit) configGet(ctx context.Context, key string) *string {
	out, err := g.raw(ctx, []string{"config", "--get", key}, nil, nil, localRead)
	if err != nil || out.code != 0 {
		return nil
	}
	value := strings.TrimSpace(string(out.stdout))
	if value == "" {
		return nil
	}
	return &value
}
func (g *LocalGit) PullModeDefault(ctx context.Context) string {
	var rebase *string
	if branch, err := g.CurrentBranch(ctx); err == nil && branch != "" && branch != "HEAD" {
		rebase = g.configGet(ctx, "branch."+branch+".rebase")
	}
	if rebase == nil {
		rebase = g.configGet(ctx, "pull.rebase")
	}
	if rebase != nil {
		switch strings.ToLower(strings.TrimSpace(*rebase)) {
		case "true", "yes", "on", "1", "merges", "m", "interactive", "i":
			return "rebase"
		}
	}
	if ff := g.configGet(ctx, "pull.ff"); ff != nil && *ff == "only" {
		return "ff_only"
	}
	return "merge"
}
func (g *LocalGit) CommitConfig(ctx context.Context) CommitConfig {
	cfg := CommitConfig{SigningKey: g.configGet(ctx, "user.signingkey")}
	if sign := g.configGet(ctx, "commit.gpgsign"); sign != nil {
		cfg.GPGSign = strings.EqualFold(*sign, "true")
	}
	if format := g.configGet(ctx, "gpg.format"); format != nil {
		switch *format {
		case "openpgp", "ssh", "x509":
			cfg.Format = format
		}
	}
	return cfg
}
func (g *LocalGit) RemoteOp(ctx context.Context, op, name string, url *string) ([]RemoteInfo, error) {
	asciiAlnum := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' }
	valid := len(name) > 0 && asciiAlnum(name[0])
	for _, c := range []byte(name) {
		if !asciiAlnum(c) && !strings.ContainsRune("._/-", rune(c)) {
			valid = false
		}
	}
	if !valid {
		return nil, invalid(fmt.Sprintf("invalid remote name '%s' — use letters, digits, then any of . _ / -", name))
	}
	if err := guardRef(name); err != nil {
		return nil, err
	}
	args := []string{"remote"}
	switch op {
	case "add", "set_url":
		if url == nil || strings.TrimSpace(*url) == "" {
			return nil, invalid("a url is required to add or re-point a remote")
		}
		value := strings.TrimSpace(*url)
		if err := ValidateRemoteURL(value); err != nil {
			return nil, err
		}
		verb := "add"
		if op == "set_url" {
			verb = "set-url"
		}
		args = append(args, verb, "--end-of-options", name, value)
	case "remove":
		args = append(args, "remove", "--end-of-options", name)
	default:
		return nil, invalid("unknown remote operation")
	}
	if _, err := g.Run(ctx, args); err != nil {
		return nil, err
	}
	return g.Remotes(g.lifecycle)
}
func (g *LocalGit) RebasePreview(ctx context.Context, onto string) (RebasePreview, error) {
	var result RebasePreview
	if err := guardRef(onto); err != nil {
		return result, err
	}
	count, err := g.RunRead(ctx, []string{"rev-list", "--count", "--end-of-options", onto + "..HEAD", "--"})
	if err != nil {
		return result, err
	}
	sha, err := g.RunRead(ctx, []string{"rev-parse", "--verify", "--end-of-options", onto})
	if err != nil {
		return result, err
	}
	result.Commits, _ = strconv.ParseUint(strings.TrimSpace(count), 10, 64)
	result.OntoSHA = strings.TrimSpace(sha)
	return result, nil
}
func (g *LocalGit) Rebase(ctx context.Context, onto string, autoStash bool) error {
	if op := g.OperationInProgress(); op != nil {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("a %s is already in progress — resolve its conflicts or abort it first", strings.ReplaceAll(*op, "_", "-"))}
	}
	if err := guardRef(onto); err != nil {
		return err
	}
	args := []string{"rebase"}
	if autoStash {
		args = append(args, "--autostash")
	}
	args = append(args, "--end-of-options", onto)
	return g.opConflictAsResult(ctx, args)
}
func (g *LocalGit) opConflictAsResult(ctx context.Context, args []string) error {
	out, err := g.raw(ctx, args, nil, nil, localWrite)
	if err != nil {
		return err
	}
	if out.code == 0 {
		return nil
	}
	combined := string(out.stdout) + "\n" + string(out.stderr)
	paths, _ := g.ConflictedPaths(g.lifecycle)
	if strings.Contains(combined, "CONFLICT") || strings.Contains(combined, "could not apply") || strings.Contains(combined, "could not revert") || len(paths) > 0 {
		return nil
	}
	return classifyError(string(out.stderr), string(out.stdout), out.code)
}
