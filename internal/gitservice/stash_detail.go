package gitservice

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"
)

const StashPatchCap = 400 * 1024

type StashFile struct {
	Path      string  `json:"path"`
	Status    string  `json:"status"`
	Additions *uint32 `json:"additions"`
	Deletions *uint32 `json:"deletions"`
}

type StashDetail struct {
	SHA       string      `json:"sha"`
	Files     []StashFile `json:"files"`
	Patch     string      `json:"patch"`
	Truncated bool        `json:"truncated"`
}

type stashLineCounts struct {
	additions *uint32
	deletions *uint32
}

func parseStashNumstat(raw string) ([]string, map[string]stashLineCounts) {
	order := []string{}
	out := map[string]stashLineCounts{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 || parts[2] == "" {
			continue
		}
		var lc stashLineCounts
		if parts[0] != "-" {
			if n, err := strconv.ParseUint(parts[0], 10, 32); err == nil {
				v := uint32(n)
				lc.additions = &v
			}
		}
		if parts[1] != "-" {
			if n, err := strconv.ParseUint(parts[1], 10, 32); err == nil {
				v := uint32(n)
				lc.deletions = &v
			}
		}
		if _, exists := out[parts[2]]; !exists {
			order = append(order, parts[2])
		}
		out[parts[2]] = lc
	}
	return order, out
}

func stashStatusWord(code string) string {
	switch {
	case strings.HasPrefix(code, "A"):
		return "added"
	case strings.HasPrefix(code, "D"):
		return "deleted"
	case strings.HasPrefix(code, "R"):
		return "renamed"
	case strings.HasPrefix(code, "C"):
		return "copied"
	default:
		return "modified"
	}
}

func (g *LocalGit) StashDetail(ctx context.Context, sha string) (StashDetail, error) {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return StashDetail{}, invalid("stash sha must not be empty")
	}
	if err := guardRef(sha); err != nil {
		return StashDetail{}, err
	}
	list, err := g.StashList(ctx)
	if err != nil {
		return StashDetail{}, err
	}
	var entry *StashInfo
	for i := range list {
		if list[i].SHA == sha {
			c := list[i]
			entry = &c
			break
		}
	}
	if entry == nil {
		return StashDetail{}, invalid("stash " + sha + " no longer exists")
	}
	base := sha + "^1"
	diffArgs := func(mode string) []string {
		args := []string{"-c", "core.quotePath=false", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames"}
		if mode != "" {
			args = append(args, mode)
		}
		return append(args, base, sha)
	}
	ns, err := g.RunRead(ctx, diffArgs("--name-status"))
	if err != nil {
		return StashDetail{}, err
	}
	num, err := g.RunRead(ctx, diffArgs("--numstat"))
	if err != nil {
		return StashDetail{}, err
	}
	trackedRes, err := g.capture(ctx, diffArgs(""), nil, nil, localRead, StashPatchCap, true, nil)
	if err != nil {
		return StashDetail{}, err
	}
	if !trackedRes.cut && trackedRes.code != 0 {
		return StashDetail{}, classifyError(string(trackedRes.stderr), string(trackedRes.stdout), trackedRes.code)
	}

	_, trackedCounts := parseStashNumstat(num)
	files := []StashFile{}
	for _, line := range strings.Split(ns, "\n") {
		line = strings.TrimRight(line, "\r")
		code, path, ok := strings.Cut(line, "\t")
		if !ok || path == "" {
			continue
		}
		lc := trackedCounts[path]
		files = append(files, StashFile{
			Path:      path,
			Status:    stashStatusWord(code),
			Additions: lc.additions,
			Deletions: lc.deletions,
		})
	}

	patch := lossyUTF8(trackedRes.stdout)
	truncated := trackedRes.cut
	if len(entry.Parents) >= 3 {
		untrackedRef := sha + "^3"
		showArgs := func(extra string) []string {
			return []string{"-c", "core.quotePath=false", "show", "--format=", extra, "--no-ext-diff", "--no-textconv", "--no-color", untrackedRef}
		}
		if uNum, uErr := g.RunRead(ctx, showArgs("--numstat")); uErr == nil {
			uOrder, uCounts := parseStashNumstat(uNum)
			hasUntracked := len(uOrder) > 0
			for _, p := range uOrder {
				lc := uCounts[p]
				files = append(files, StashFile{
					Path:      p,
					Status:    "untracked",
					Additions: lc.additions,
					Deletions: lc.deletions,
				})
			}
			if !truncated {
				sep := 0
				if patch != "" && !strings.HasSuffix(patch, "\n") {
					sep = 1
				}
				rem := StashPatchCap - len(patch) - sep
				if rem > 0 {
					if uPatch, pErr := g.capture(ctx, showArgs("--patch"), nil, nil, localRead, StashPatchCap, true, nil); pErr == nil && (uPatch.cut || uPatch.code == 0) {
						if len(uPatch.stdout) > 0 && sep == 1 {
							patch += "\n"
						}
						if len(uPatch.stdout) > rem {
							patch += lossyUTF8(uPatch.stdout[:rem])
							truncated = true
						} else {
							patch += lossyUTF8(uPatch.stdout)
							truncated = truncated || uPatch.cut
						}
					}
				} else if hasUntracked {
					truncated = true
				}
			}
		}
	}

	if len(patch) > StashPatchCap {
		truncated = true
		cut := StashPatchCap
		for cut > 0 && !utf8.RuneStart(patch[cut]) {
			cut--
		}
		patch = patch[:cut]
	}

	return StashDetail{
		SHA:       sha,
		Files:     files,
		Patch:     patch,
		Truncated: truncated,
	}, nil
}
