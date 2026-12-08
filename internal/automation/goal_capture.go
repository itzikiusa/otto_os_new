package automation

import (
	"context"
	"os"
	"otto/internal/rustutf8"
	"path/filepath"
	"sort"
	"strings"
)

const goalCaptureCap = 8 * 1024 * 1024
const goalCaptureMarker = "\n[otto: evidence capture truncated]\n"

func goalDiffSafetyArgs(listed []byte) []string {
	names := map[string]struct{}{}
	for _, line := range strings.Split(rustutf8.Lossy(listed), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		rest, ok := strings.CutPrefix(fields[0], "filter.")
		if !ok {
			continue
		}
		name := rest
		if i := strings.LastIndexByte(rest, '.'); i >= 0 {
			switch rest[i+1:] {
			case "clean", "smudge", "process", "required":
				name = rest[:i]
			}
		}
		valid := name != ""
		for _, c := range name {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
				valid = false
				break
			}
		}
		if valid {
			names[name] = struct{}{}
		}
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	args := []string{"--attr-source=4b825dc642cb6eb9a060e54bf8d69288fbee4904"}
	for _, name := range sorted {
		for _, kind := range []string{"clean", "smudge", "process"} {
			args = append(args, "-c", "filter."+name+"."+kind+"=")
		}
	}
	return args
}

// CaptureGoalWork reads actual working bytes without staging or temporary
// commits. Existing gitservice owns the sole bounded process/capture mechanism.
func CaptureGoalWork(ctx context.Context, cwd string, base *string) (string, error) {
	from := "HEAD"
	if base != nil && *base != "" {
		from = *base
	}
	if strings.HasPrefix(from, "-") {
		return "", invalid("invalid goal base")
	}
	git := automationGitHost().OpenWorktree(ctx, cwd)
	defer git.Close()
	// Source metadata lookup is best-effort. The shared raw delegate additionally
	// caps this config listing at8MiB; source's listing output itself is unbounded.
	// That scale distinction is retained as an explicit review boundary.
	listed, metadataError := git.ReadRawCapped(ctx, []string{"config", "--get-regexp", `^filter\.`}, goalCaptureCap)
	if listed.Cut {
		return "", internal("capture goal work: filter configuration exceeds 8 MiB")
	}
	if metadataError != nil {
		listed.Stdout = nil
	}
	safety := goalDiffSafetyArgs(listed.Stdout)
	read := func(args []string, cap int) (bool, []byte, error) {
		full := append(append([]string{}, safety...), args...)
		out, e := git.ReadRawCapped(ctx, full, cap)
		if e != nil {
			return false, nil, internal("capture goal work: " + e.Error())
		}
		// Rust take(cap) considers exact capacity a cut, even if the process would
		// otherwise exit normally; zero-cap takes are successful-and-cut as well.
		cut := out.Cut || len(out.Stdout) >= cap
		return out.ExitCode == 0 || cut, out.Stdout, nil
	}
	diff := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color"}
	left := func(text string) int { return max(0, goalCaptureCap-len(text)) }
	ok, tracked, e := read(append(append([]string{}, diff...), from, "--"), goalCaptureCap)
	if e != nil {
		return "", e
	}
	text := rustutf8.Lossy(tracked)
	if !ok {
		_, staged, e := read(append(append([]string{}, diff...), "--cached", "--"), goalCaptureCap)
		if e != nil {
			return "", e
		}
		text = rustutf8.Lossy(staged)
		_, unstaged, e := read(append(append([]string{}, diff...), "--"), left(text))
		if e != nil {
			return "", e
		}
		text += rustutf8.Lossy(unstaged)
	}
	_, untracked, e := read([]string{"ls-files", "--others", "--exclude-standard", "-z"}, goalCaptureCap)
	if e != nil {
		return "", e
	}
	for _, raw := range strings.Split(string(untracked), "\x00") {
		if raw == "" {
			continue
		}
		if left(text) == 0 {
			break
		}
		path := rustutf8.Lossy([]byte(raw))
		// Lstat deliberately excludes symlinks, FIFOs, sockets and devices. They
		// must not become a blocking git diff --no-index input.
		info, e := os.Lstat(filepath.Join(cwd, path))
		if e != nil || !info.Mode().IsRegular() {
			continue
		}
		args := append(append([]string{}, diff...), "--no-index", "--", "/dev/null", path)
		_, patch, e := read(args, left(text))
		if e != nil {
			return "", e
		}
		text += rustutf8.Lossy(patch)
	}
	if len(text) >= goalCaptureCap {
		text += goalCaptureMarker
	}
	return text, nil
}
