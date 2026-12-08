package gitservice

import (
	"context"
	"strconv"
	"strings"
	"sync"
)

type RefBranch struct {
	Name           string   `json:"name"`
	IsCurrent      bool     `json:"is_current"`
	Upstream       *string  `json:"upstream"`
	Remote         bool     `json:"remote"`
	Ahead          uint32   `json:"ahead"`
	Behind         uint32   `json:"behind"`
	MergedIntoBase bool     `json:"merged_into_base"`
	MergedInto     []string `json:"merged_into,omitempty"`
	SHA            string   `json:"sha"`
}
type RefTag struct {
	Name string `json:"name"`
	SHA  string `json:"sha"`
}
type RefsResponse struct {
	Local      []RefBranch `json:"local"`
	Remote     []RefBranch `json:"remote"`
	Tags       []RefTag    `json:"tags"`
	BaseBranch *string     `json:"base_branch"`
}

func parseTracking(value string) (uint32, uint32) {
	var a, b uint32
	for _, part := range strings.Split(value, ",") {
		fields := strings.Fields(part)
		if len(fields) != 2 {
			continue
		}
		count, _ := strconv.ParseUint(fields[1], 10, 32)
		if fields[0] == "ahead" {
			a = uint32(count)
		}
		if fields[0] == "behind" {
			b = uint32(count)
		}
	}
	return a, b
}
func (g *LocalGit) verify(ctx context.Context, reference string) bool {
	if guardRef(reference) != nil {
		return false
	}
	out, err := g.raw(ctx, []string{"rev-parse", "-q", "--verify", reference + "^{commit}"}, nil, nil, localRead)
	return err == nil && out.code == 0
}
func (g *LocalGit) DefaultBranch(ctx context.Context) *string {
	if out, err := g.RunRead(ctx, []string{"symbolic-ref", "refs/remotes/origin/HEAD"}); err == nil {
		if branch, ok := strings.CutPrefix(strings.TrimSpace(out), "refs/remotes/origin/"); ok && branch != "" {
			return ptr(branch)
		}
	}
	for _, branch := range []string{"main", "master", "develop", "trunk"} {
		if g.verify(ctx, "refs/heads/"+branch) {
			return ptr(branch)
		}
	}
	for _, branch := range []string{"origin/main", "origin/master"} {
		if g.verify(ctx, branch) {
			return ptr(strings.TrimPrefix(branch, "origin/"))
		}
	}
	return nil
}
func (g *LocalGit) ResolveCleanupBase(ctx context.Context, override *string) *string {
	if override != nil && strings.TrimSpace(*override) != "" {
		branch := strings.TrimSpace(*override)
		if g.verify(ctx, "refs/heads/"+branch) || g.verify(ctx, branch) {
			return ptr(branch)
		}
	}
	return g.DefaultBranch(ctx)
}
func (g *LocalGit) Refs(ctx context.Context, override *string) (RefsResponse, error) {
	args := [][]string{{"for-each-ref", "--format=%(refname:lstrip=2)\t%(upstream:short)\t%(HEAD)\t%(objectname)\t%(upstream:track,nobracket)", "refs/heads"}, {"for-each-ref", "--format=%(refname)\t%(objectname)", "refs/remotes"}, {"for-each-ref", "--sort=refname", "--sort=-creatordate", "--format=%(refname:short)\t%(objectname)\t%(*objectname)", "refs/tags"}}
	var values [3]string
	var failures [3]error
	var base *string
	var jobs sync.WaitGroup
	for i := range args {
		jobs.Add(1)
		go func(i int) { defer jobs.Done(); values[i], failures[i] = g.RunRead(ctx, args[i]) }(i)
	}
	jobs.Add(1)
	go func() { defer jobs.Done(); base = g.ResolveCleanupBase(ctx, override) }()
	jobs.Wait()
	for _, err := range failures {
		if err != nil {
			return RefsResponse{}, err
		}
	}
	result := RefsResponse{Local: []RefBranch{}, Remote: []RefBranch{}, Tags: []RefTag{}, BaseBranch: base}
	locals := map[string]bool{}
	remotes := map[string]bool{}
	for _, line := range strings.Split(values[0], "\n") {
		fields := strings.SplitN(line, "\t", 5)
		if len(fields) < 4 {
			continue
		}
		branch := RefBranch{Name: fields[0], IsCurrent: strings.TrimSpace(fields[2]) == "*", SHA: strings.TrimSpace(fields[3]), MergedInto: []string{}}
		if fields[1] != "" {
			branch.Upstream = ptr(fields[1])
		}
		if len(fields) > 4 {
			branch.Ahead, branch.Behind = parseTracking(fields[4])
		}
		result.Local = append(result.Local, branch)
		locals[branch.Name] = true
	}
	for _, line := range strings.Split(values[1], "\n") {
		fields := strings.SplitN(line, "\t", 2)
		if len(fields) != 2 || strings.HasSuffix(fields[0], "/HEAD") {
			continue
		}
		name := strings.TrimPrefix(fields[0], "refs/remotes/")
		result.Remote = append(result.Remote, RefBranch{Name: name, Remote: true, SHA: strings.TrimSpace(fields[1]), MergedInto: []string{}})
		remotes[name] = true
	}
	for _, line := range strings.Split(values[2], "\n") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) < 2 {
			continue
		}
		sha := strings.TrimSpace(fields[1])
		if len(fields) > 2 && strings.TrimSpace(fields[2]) != "" {
			sha = strings.TrimSpace(fields[2])
		}
		result.Tags = append(result.Tags, RefTag{Name: strings.TrimSpace(fields[0]), SHA: sha})
	}
	type integration struct{ label, revision string }
	integrations := []integration{}
	seen := map[string]bool{}
	add := func(label string) {
		name := strings.TrimPrefix(label, "origin/")
		if seen[name] {
			return
		}
		seen[name] = true
		if locals[label] {
			integrations = append(integrations, integration{label, label})
		} else if remotes[label] {
			integrations = append(integrations, integration{label, label})
		} else if remotes["origin/"+label] {
			integrations = append(integrations, integration{label, "origin/" + label})
		} else if base != nil && label == *base {
			integrations = append(integrations, integration{label, label})
		}
	}
	if base != nil {
		add(*base)
	}
	for _, name := range []string{"develop", "main", "master"} {
		add(name)
	}
	for index, integration := range integrations {
		oid := ""
		for _, branch := range result.Local {
			if branch.Name == integration.revision {
				oid = branch.SHA
				break
			}
		}
		if oid == "" {
			for _, branch := range result.Remote {
				if branch.Name == integration.revision {
					oid = branch.SHA
					break
				}
			}
		}
		merged := g.mergedRefs(ctx, integration.revision, values[0], values[1], oid)
		for i := range result.Local {
			branch := &result.Local[i]
			landed := merged["refs/heads/"+branch.Name]
			if base != nil && index == 0 {
				branch.MergedIntoBase = landed && branch.Name != *base
			}
			if landed && !seen[branch.Name] {
				branch.MergedInto = append(branch.MergedInto, integration.label)
			}
		}
		for i := range result.Remote {
			branch := &result.Remote[i]
			landed := merged["refs/remotes/"+branch.Name]
			_, own, _ := strings.Cut(branch.Name, "/")
			if base != nil && index == 0 {
				branch.MergedIntoBase = landed && own != strings.TrimPrefix(*base, "origin/")
			}
			if landed && !seen[own] {
				branch.MergedInto = append(branch.MergedInto, integration.label)
			}
		}
	}
	return result, nil
}
