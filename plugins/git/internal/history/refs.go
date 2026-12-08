package history

import (
	"context"
	"sort"
	"strconv"
	"strings"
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
	var ahead, behind uint32
	for _, part := range strings.Split(value, ",") {
		fields := strings.Fields(part)
		if len(fields) != 2 {
			continue
		}
		count, _ := strconv.ParseUint(fields[1], 10, 32)
		switch fields[0] {
		case "ahead":
			ahead = uint32(count)
		case "behind":
			behind = uint32(count)
		}
	}
	return ahead, behind
}

func (g *LocalGit) resolveCommit(ctx context.Context, ref string) string {
	if guardRef(ref) != nil || ref == "" {
		return ""
	}
	out, _ := g.RunRead(ctx, []string{"rev-parse", "-q", "--verify", "--end-of-options", ref + "^{commit}"})
	return strings.TrimSpace(out)
}

func (g *LocalGit) Refs(ctx context.Context, override *string) (RefsResponse, error) {
	// Read complete refs and configured tracking in one command. Use full names
	// to avoid abbreviation changes when a branch and tag share a name.
	const format = "%(refname)%09%(objectname)%09%(objecttype)%09%(HEAD)%09%(upstream)%09%(upstream:track,nobracket)%09%(symref)%09%(*objectname)%09%(*objecttype)%09%(creatordate:unix)"
	text, err := g.RunRead(ctx, []string{"for-each-ref", "--sort=refname", "--format=" + format, "refs/heads", "refs/remotes", "refs/tags"})
	if err != nil {
		return RefsResponse{}, err
	}

	type datedTag struct {
		RefTag
		created int64
	}
	result := RefsResponse{Local: []RefBranch{}, Remote: []RefBranch{}, Tags: []RefTag{}}
	tags := []datedTag{}
	locals := map[string]string{}
	remotes := map[string]string{}
	originHead := ""
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 10 {
			continue
		}
		refName, oid, kind := fields[0], fields[1], fields[2]
		switch {
		case strings.HasPrefix(refName, "refs/heads/") && kind == "commit":
			name := strings.TrimPrefix(refName, "refs/heads/")
			row := RefBranch{Name: name, SHA: oid, IsCurrent: fields[3] == "*"}
			if fields[4] != "" {
				row.Upstream = ptr(strings.TrimPrefix(strings.TrimPrefix(fields[4], "refs/heads/"), "refs/remotes/"))
			}
			row.Ahead, row.Behind = parseTracking(fields[5])
			result.Local = append(result.Local, row)
			locals[name] = oid
		case refName == "refs/remotes/origin/HEAD":
			originHead, _ = strings.CutPrefix(fields[6], "refs/remotes/origin/")
		case strings.HasPrefix(refName, "refs/remotes/") && !strings.HasSuffix(refName, "/HEAD"):
			if kind != "commit" {
				oid = g.resolveCommit(ctx, refName)
			}
			if oid == "" {
				continue
			}
			name := strings.TrimPrefix(refName, "refs/remotes/")
			result.Remote = append(result.Remote, RefBranch{Name: name, SHA: oid, Remote: true})
			remotes[name] = oid
		case strings.HasPrefix(refName, "refs/tags/"):
			created, _ := strconv.ParseInt(fields[9], 10, 64)
			if kind == "tag" && fields[7] != "" {
				oid = fields[7]
				if fields[8] == "tag" {
					if commit := g.resolveCommit(ctx, refName); commit != "" {
						oid = commit
					}
				}
			}
			tags = append(tags, datedTag{RefTag{strings.TrimPrefix(refName, "refs/tags/"), oid}, created})
		}
	}
	sort.SliceStable(tags, func(i, j int) bool { return tags[i].created > tags[j].created })
	for _, t := range tags {
		result.Tags = append(result.Tags, t.RefTag)
	}

	type integration struct{ label, ref, oid string }
	integrations := []integration{}
	seen := map[string]bool{}
	base := ""
	if override != nil {
		candidate := strings.TrimSpace(*override)
		if locals[candidate] != "" || g.resolveCommit(ctx, candidate) != "" {
			base = candidate
		}
	}
	if base == "" {
		base = originHead
	}
	if base == "" {
		for _, candidate := range []string{"main", "master", "develop", "trunk"} {
			if locals[candidate] != "" {
				base = candidate
				break
			}
		}
	}
	if base == "" {
		for _, candidate := range []string{"main", "master"} {
			if remotes["origin/"+candidate] != "" {
				base = candidate
				break
			}
		}
	}

	addIntegration := func(label string, allowCommit bool) {
		if seen[strings.TrimPrefix(label, "origin/")] {
			return
		}
		var ref, oid string
		switch {
		case locals[label] != "":
			ref, oid = "refs/heads/"+label, locals[label]
		case remotes["origin/"+label] != "":
			ref, oid = "refs/remotes/origin/"+label, remotes["origin/"+label]
		case allowCommit:
			ref, oid = label, g.resolveCommit(ctx, label)
		default:
			return
		}
		seen[strings.TrimPrefix(label, "origin/")] = true
		integrations = append(integrations, integration{label, ref, oid})
	}
	if base != "" {
		result.BaseBranch = ptr(base)
		addIntegration(base, true)
	}
	for _, name := range []string{"develop", "main", "master"} {
		addIntegration(name, false)
	}

	for index, branch := range integrations {
		if branch.oid == "" {
			continue
		}
		merged, err := g.mergedRefs(ctx, branch.oid, text)
		if err != nil {
			return RefsResponse{}, err
		}
		mergeRows := func(rows []RefBranch, prefix string) {
			for i := range rows {
				row := &rows[i]
				if !merged[prefix+row.Name] {
					continue
				}
				if index == 0 && result.BaseBranch != nil {
					isBase := row.Name == base
					if row.Remote {
						isBase = row.Name == "origin/"+base
					}
					row.MergedIntoBase = !isBase
				}
				own := row.Name
				if row.Remote {
					if _, short, ok := strings.Cut(row.Name, "/"); ok {
						own = short
					}
				}
				if !seen[own] {
					row.MergedInto = append(row.MergedInto, branch.label)
				}
			}
		}
		mergeRows(result.Local, "refs/heads/")
		mergeRows(result.Remote, "refs/remotes/")
	}
	return result, nil
}
