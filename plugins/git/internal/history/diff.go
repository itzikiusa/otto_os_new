package history

import (
	"context"
	"strings"
	"unicode"
)

type DiffTarget struct {
	Kind string
	A    string
	B    string
}

func ParseDiffTarget(value string) (DiffTarget, error) {
	switch value {
	case "worktree", "working", "staged":
		return DiffTarget{Kind: value}, nil
	}
	if sha, ok := strings.CutPrefix(value, "commit:"); ok {
		if sha == "" {
			return DiffTarget{}, invalid("empty commit sha")
		}
		if err := guardRef(sha); err != nil {
			return DiffTarget{}, err
		}
		return DiffTarget{Kind: "commit", A: sha}, nil
	}
	if revs, ok := strings.CutPrefix(value, "range:"); ok {
		delimiter := ".."
		kind := "range"
		if strings.Contains(revs, "...") {
			delimiter = "..."
			kind = "merge_base"
		}
		a, b, ok := strings.Cut(revs, delimiter)
		if ok && a != "" && b != "" && strings.IndexFunc(a+b, unicode.IsSpace) < 0 {
			if err := guardRef(a); err != nil {
				return DiffTarget{}, err
			}
			if err := guardRef(b); err != nil {
				return DiffTarget{}, err
			}
			return DiffTarget{Kind: kind, A: a, B: b}, nil
		}
		return DiffTarget{}, invalid("bad range: " + revs)
	}
	return DiffTarget{}, invalid("bad diff target: " + value)
}
func diffPaths(options DiffOptions) []string {
	paths := []string{}
	for _, p := range []*string{options.Path, options.OldPath} {
		if p != nil && *p != "" && (len(paths) == 0 || paths[0] != *p) {
			paths = append(paths, *p)
		}
	}
	return paths
}

func diffArgs(target DiffTarget, paths []string, options DiffOptions) []string {
	sub := "diff"
	if target.Kind == "commit" {
		sub = "show"
	}
	args := []string{"-c", "core.quotePath=false", sub, "--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/", "--submodule=short", "--ignore-submodules=dirty"}
	if options.Summary {
		args = append(args, "--raw", "--numstat", "-z")
	} else {
		args = append(args, "-U3")
	}
	args = append(args, "-M", "-l1000")
	if options.IgnoreWhitespace {
		args = append(args, "-w")
	}
	switch target.Kind {
	case "working":
		args = append(args, "HEAD")
	case "staged":
		args = append(args, "--cached")
	case "commit":
		args = append(args, "-m", "--first-parent", "--format=", "--end-of-options", target.A)
	case "range", "merge_base":
		sep := ".."
		if target.Kind == "merge_base" {
			sep = "..."
		}
		args = append(args, "--end-of-options", target.A+sep+target.B)
	}
	if len(paths) > 0 {
		args = append([]string{"--literal-pathspecs"}, args...)
		args = append(args, "--")
		args = append(args, paths...)
	}
	return args
}

func (g *LocalGit) Diff(ctx context.Context, target DiffTarget, options DiffOptions) (DiffResponse, error) {
	paths := diffPaths(options)
	for _, path := range paths {
		if err := guardPath(path); err != nil {
			return DiffResponse{}, err
		}
	}
	raw, err := g.capture(ctx, diffArgs(target, paths, options), stdoutCeiling, false, nil, 0)
	if err != nil {
		return DiffResponse{}, err
	}
	renamesIncomplete := strings.Contains(string(raw.stderr), "rename detection was skipped")
	if raw.code != 0 {
		stderr := lossyUTF8(raw.stderr)
		if target.Kind != "working" || !(strings.Contains(stderr, "ambiguous argument 'HEAD'") ||
			strings.Contains(stderr, "bad revision 'HEAD'") || strings.Contains(stderr, "unknown revision")) {
			return DiffResponse{}, classifyError(stderr, lossyUTF8(raw.stdout), raw.code)
		}
		raw.stdout = nil
		for _, kind := range []string{"staged", "worktree"} {
			alternate, err := g.capture(ctx, diffArgs(DiffTarget{Kind: kind}, paths, options), stdoutCeiling-len(raw.stdout), false, nil, 0)
			if err != nil {
				return DiffResponse{}, err
			}
			if alternate.code != 0 {
				return DiffResponse{}, classifyError(lossyUTF8(alternate.stderr), lossyUTF8(alternate.stdout), alternate.code)
			}
			renamesIncomplete = renamesIncomplete || strings.Contains(string(alternate.stderr), "rename detection was skipped")
			raw.stdout = append(raw.stdout, alternate.stdout...)
		}
	}
	var result DiffResponse
	if options.Summary {
		result = ParseRawNumstat(raw.stdout)
	} else {
		mutable := target.Kind == "working" || target.Kind == "worktree" || target.Kind == "staged"
		result = ParseDiff(raw.stdout, options.Caps, mutable)
	}
	if renamesIncomplete {
		result.RenamesIncomplete = truePtr()
	}
	if target.Kind == "working" {
		if err := g.appendUntrackedDiff(ctx, paths, options, &result, len(raw.stdout)); err != nil {
			return DiffResponse{}, err
		}
	}
	fillTotals(&result)
	return result, nil
}
