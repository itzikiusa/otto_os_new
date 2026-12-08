package gitservice

import (
	"bytes"
	"context"
	"os"
	"otto/internal/core"
	"strings"
	"unicode/utf8"
)

// WorkingDiffWithUntrackedCapped returns tracked staged+unstaged changes
// against HEAD, followed by untracked patches. It never refreshes/stages the
// index, including unborn HEAD. Output and every child capture are bounded.
// The bool reports the source byte/name-window/file-count incompleteness rules.
func (g *LocalGit) WorkingDiffWithUntrackedCapped(ctx context.Context, maximum int) (string, bool, error) {
	if maximum < 0 {
		return "", false, invalid("diff byte cap must not be negative")
	}
	maximum = min(maximum, StdoutCeiling)
	if maximum == 0 {
		return "", true, nil
	}
	base := "HEAD"
	head, e := g.raw(ctx, []string{"rev-parse", "--verify", "--quiet", "--end-of-options", "HEAD^{commit}"}, nil, nil, localRead)
	if e != nil || head.code != 0 {
		tree, err := g.raw(ctx, []string{"hash-object", "-t", "tree", "--stdin"}, []byte{}, nil, localRead)
		if err != nil {
			return "", false, err
		}
		if tree.code != 0 {
			return "", false, core.Error{Kind: core.Upstream, Detail: lossyUTF8(tree.stderr)}
		}
		base = strings.TrimSpace(lossyUTF8(tree.stdout))
	}
	tracked, e := g.capture(ctx, rawDiffArguments("--end-of-options", base, "--"), nil, nil, localRead, maximum, true, nil)
	if e != nil {
		return "", false, e
	}
	if tracked.code != 0 {
		return "", false, classifyError(lossyUTF8(tracked.stderr), lossyUTF8(tracked.stdout), tracked.code)
	}
	out, cut := tracked.stdout, tracked.cut
	if !cut {
		names, e := g.capture(ctx, []string{"ls-files", "-z", "--others", "--exclude-standard"}, nil, nil, localRead, 64*1024, true, nil)
		if e != nil {
			return "", false, e
		}
		if names.code != 0 {
			return "", false, classifyError(lossyUTF8(names.stderr), lossyUTF8(names.stdout), names.code)
		}
		cut = names.cut
		// Match split_inclusive: an incomplete trailing name is never interpreted
		// as another file when the 64KiB capture ends in the middle of a record.
		rest := names.stdout
		for index := 0; len(rest) > 0; index++ {
			end := bytes.IndexByte(rest, 0)
			if index == 128 || end < 0 || len(out) >= maximum {
				cut = true
				break
			}
			name := rest[:end]
			rest = rest[end+1:]
			if !utf8.Valid(name) {
				cut = true
				continue
			}
			remaining := maximum - len(out)
			patch, err := g.capture(ctx, rawDiffArguments("--no-index", "--", os.DevNull, string(name)), nil, []string{"GIT_LITERAL_PATHSPECS=1"}, localRead, min(remaining+1, StdoutCeiling), true, nil)
			if err != nil {
				return "", false, err
			}
			if patch.code != 0 && patch.code != 1 {
				return "", false, core.Error{Kind: core.Upstream, Detail: lossyUTF8(patch.stderr)}
			}
			// Source exec returns the captured bytes rather than a separate cut flag;
			// the remaining+1 sentinel determines aggregate truncation. Keep the
			// shared absolute child ceiling even at the maximum requested budget.
			cut = cut || len(patch.stdout) > remaining
			out = append(out, patch.stdout[:min(len(patch.stdout), remaining)]...)
		}
	}
	text := lossyUTF8(out)
	if len(text) > maximum {
		end := maximum
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end]
		cut = true
	}
	return text, cut, nil
}
