package gitservice

import (
	"context"
	"strings"
	"time"
)

const RawReadCeiling = 8 * 1024 * 1024

type RawReadResult struct {
	Stdout   []byte
	ExitCode int
	Cut      bool
}

// ReadRawCapped is the source Goal evidence read boundary. Only the explicit
// non-mutating Goal forms are accepted; aliases/config writes/output-file flags
// cannot use this raw-exit boundary. Nonzero Git exits remain observable.
func (g *LocalGit) ReadRawCapped(ctx context.Context, args []string, limit int) (RawReadResult, error) {
	if limit < 0 || limit > RawReadCeiling {
		return RawReadResult{}, invalid("raw Git read capacity must be between 0 and 8 MiB")
	}
	if !goalReadArguments(args) {
		return RawReadResult{}, invalid("unsupported raw Git evidence read arguments")
	}
	probe := limit
	if probe == 0 {
		probe = 1
	}
	out, e := g.captureWithOptions(ctx, args, nil, nil, localRead, probe, true, nil, 60*time.Second, true)
	got := RawReadResult{Stdout: out.stdout, ExitCode: out.code, Cut: out.cut}
	if limit == 0 {
		got.Cut = got.Cut || len(got.Stdout) > 0
		got.Stdout = []byte{}
	}
	return got, e
}
func goalReadArguments(args []string) bool {
	equal := func(a, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	if equal(args, []string{"config", "--get-regexp", `^filter\.`}) {
		return true
	}
	i := 0
	if len(args) > 0 && strings.HasPrefix(args[0], "--attr-source=") {
		if args[0] != "--attr-source=4b825dc642cb6eb9a060e54bf8d69288fbee4904" {
			return false
		}
		i++
	}
	for i < len(args) && args[i] == "-c" {
		if i+1 >= len(args) || !goalFilterOverride(args[i+1]) {
			return false
		}
		i += 2
	}
	rest := args[i:]
	if equal(rest, []string{"ls-files", "--others", "--exclude-standard", "-z"}) {
		return true
	}
	flags := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color"}
	if len(rest) < len(flags) || !equal(rest[:len(flags)], flags) {
		return false
	}
	tail := rest[len(flags):]
	if equal(tail, []string{"--"}) || equal(tail, []string{"--cached", "--"}) {
		return true
	}
	if len(tail) == 2 && tail[1] == "--" && tail[0] != "" && !strings.HasPrefix(tail[0], "-") {
		return true
	}
	return len(tail) == 4 && tail[0] == "--no-index" && tail[1] == "--" && tail[2] == "/dev/null"
}
func goalFilterOverride(v string) bool {
	if !strings.HasPrefix(v, "filter.") || !strings.HasSuffix(v, "=") {
		return false
	}
	v = strings.TrimSuffix(strings.TrimPrefix(v, "filter."), "=")
	index := strings.LastIndex(v, ".")
	if index <= 0 {
		return false
	}
	kind := v[index+1:]
	if kind != "clean" && kind != "smudge" && kind != "process" {
		return false
	}
	for _, r := range v[:index] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}
