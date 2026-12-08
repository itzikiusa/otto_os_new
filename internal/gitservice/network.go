package gitservice

import (
	"context"
	"strings"
)

type RemoteInfo struct {
	Name     string `json:"name"`
	FetchURL string `json:"fetch_url"`
	PushURL  string `json:"push_url"`
}

func (g *LocalGit) Remotes(ctx context.Context) ([]RemoteInfo, error) {
	text, err := g.RunRead(ctx, []string{"remote", "-v"})
	if err != nil {
		return nil, err
	}
	order := []string{}
	remotes := map[string]*RemoteInfo{}
	for _, line := range strings.Split(text, "\n") {
		name, rest, ok := strings.Cut(strings.TrimRight(line, "\r\n \t"), "\t")
		if !ok {
			continue
		}
		at := strings.LastIndex(rest, " ")
		value, kind := rest, "fetch"
		if at >= 0 {
			value, kind = rest[:at], strings.Trim(rest[at+1:], "()")
		}
		entry := remotes[name]
		if entry == nil {
			entry = &RemoteInfo{Name: name}
			remotes[name] = entry
			order = append(order, name)
		}
		value = StripURLUserinfo(strings.TrimSpace(value))
		if kind == "push" {
			entry.PushURL = value
		} else {
			entry.FetchURL = value
		}
	}
	result := []RemoteInfo{}
	for _, name := range order {
		result = append(result, *remotes[name])
	}
	return result, nil
}
func (g *LocalGit) remoteRaw(ctx context.Context, args []string, credential *TransportCredential) (commandResult, error) {
	var environment []string
	if credential != nil {
		helper, err := credential.Askpass()
		if err != nil {
			return commandResult{}, err
		}
		defer helper.Close()
		environment = helper.Environment()
	}
	return g.raw(ctx, args, nil, environment, remote)
}
func combinedOutput(out commandResult) string {
	a, b := stripNoise(string(out.stdout)), stripNoise(string(out.stderr))
	if a != "" && b != "" {
		return a + "\n" + b
	}
	return a + b
}
func (g *LocalGit) remoteCommand(ctx context.Context, args []string, credential *TransportCredential) (string, error) {
	out, err := g.remoteRaw(ctx, args, credential)
	if err != nil {
		return "", err
	}
	if out.code != 0 {
		return "", classifyError(string(out.stderr), string(out.stdout), out.code)
	}
	return combinedOutput(out), nil
}
func (g *LocalGit) DeleteRemoteBranch(ctx context.Context, remoteName, name string, credential *TransportCredential) (string, error) {
	if err := guardRef(remoteName); err != nil {
		return "", err
	}
	if err := guardRef(name); err != nil {
		return "", err
	}
	remotes, err := g.Remotes(ctx)
	if err != nil {
		return "", err
	}
	exists := false
	for _, remote := range remotes {
		if remote.Name == remoteName {
			exists = true
		}
	}
	if !exists {
		return "", invalid("no remote named '" + remoteName + "'")
	}
	out, err := g.remoteRaw(ctx, []string{"push", remoteName, "--delete", name}, credential)
	if err != nil {
		return "", err
	}
	absent := out.code != 0 && strings.Contains(string(out.stderr), "remote ref does not exist")
	if out.code != 0 && !absent {
		return "", classifyError(string(out.stderr), string(out.stdout), out.code)
	}
	_, _ = g.Run(ctx, []string{"update-ref", "-d", "refs/remotes/" + remoteName + "/" + name})
	if absent {
		return remoteName + "/" + name + " was already absent on " + remoteName + "; pruned the stale local tracking ref", nil
	}
	return combinedOutput(out), nil
}
func (g *LocalGit) PushTag(ctx context.Context, name string, credential *TransportCredential) (string, error) {
	if err := guardRef(name); err != nil {
		return "", err
	}
	return g.remoteCommand(ctx, []string{"push", "origin", "refs/tags/" + name}, credential)
}
func (g *LocalGit) DeleteRemoteTag(ctx context.Context, name string, credential *TransportCredential) (string, error) {
	if err := guardRef(name); err != nil {
		return "", err
	}
	return g.remoteCommand(ctx, []string{"push", "origin", "--delete", "refs/tags/" + name}, credential)
}
func (g *LocalGit) Fetch(ctx context.Context, credential *TransportCredential) (string, error) {
	output, err := g.remoteCommand(ctx, []string{"fetch", "--prune"}, credential)
	if err == nil {
		g.SeedCommitGraph()
	}
	return output, err
}
