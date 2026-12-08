// Package daemonpath restores source daemon launchd tool discovery without
// changing HOME, credentials, copied selectors, or caller-owned environments.
package daemonpath

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

type Options struct {
	IsDir func(string) bool
	Probe func(string, []string, []string) (string, bool)
}

func lookup(environment []string, key string) (string, bool) {
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, key+"="); ok {
			return value, true
		}
	}
	return "", false
}
func replacePath(environment []string, path string) []string {
	result := make([]string, 0, len(environment)+1)
	placed := false
	for _, entry := range environment {
		if strings.HasPrefix(entry, "PATH=") {
			if !placed {
				result = append(result, "PATH="+path)
				placed = true
			}
			continue
		}
		result = append(result, entry)
	}
	if !placed {
		result = append(result, "PATH="+path)
	}
	return result
}
func prepend(environment []string, dirs []string, isDir func(string) bool) []string {
	current, _ := lookup(environment, "PATH")
	if !utf8.ValidString(current) {
		current = ""
	}
	existing := strings.Split(current, ":")
	parts := make([]string, 0, len(dirs)+1)
	for _, dir := range dirs {
		present := false
		for _, old := range existing {
			if dir == old {
				present = true
				break
			}
		}
		if !present && isDir != nil && isDir(dir) {
			parts = append(parts, dir)
		}
	}
	if len(parts) == 0 {
		return environment
	}
	// Source keeps each original PATH entry in place and prepends only new dirs.
	parts = append(parts, current)
	return replacePath(environment, strings.Join(parts, ":"))
}

// Augment is a pure projection over captured environment and explicit IO
// capabilities. Each optional probe receives its own derived environment copy.
func Augment(environment []string, o Options) []string {
	result := append([]string(nil), environment...)
	home, _ := lookup(result, "HOME")
	if !utf8.ValidString(home) {
		home = ""
	}
	result = prepend(result, []string{home + "/.local/bin", home + "/.bun/bin", home + "/.claude/local", home + "/.cargo/bin", home + "/bin", home + "/go/bin", home + "/Library/Application Support/Otto/bin", "/opt/homebrew/bin", "/usr/local/bin"}, o.IsDir)
	if o.Probe != nil {
		if out, ok := o.Probe("npm", []string{"prefix", "-g"}, append([]string(nil), result...)); ok {
			prefix := strings.TrimSpace(strings.ToValidUTF8(out, "\uFFFD"))
			result = prepend(result, []string{prefix + "/bin"}, o.IsDir)
		}
		// GOPATH discovery must not select or download a module's toolchain.
		// Restrict only this disposable introspection environment; the caller's
		// runtime/build policy and configured GOPATH/GOENV remain unchanged.
		goEnvironment := make([]string, 0, len(result)+1)
		for _, entry := range result {
			if !strings.HasPrefix(entry, "GOTOOLCHAIN=") {
				goEnvironment = append(goEnvironment, entry)
			}
		}
		goEnvironment = append(goEnvironment, "GOTOOLCHAIN=local")
		if out, ok := o.Probe("go", []string{"env", "GOPATH"}, goEnvironment); ok {
			prefix := strings.TrimSpace(strings.ToValidUTF8(out, "\uFFFD"))
			if prefix != "" {
				result = prepend(result, []string{prefix + "/bin"}, o.IsDir)
			}
		}
	}
	return result
}

type probeOutput struct {
	data     []byte
	overflow bool
}

func (b *probeOutput) Write(raw []byte) (int, error) {
	const limit = 1 << 20
	n := len(raw)
	remaining := limit - len(b.data)
	if len(raw) > remaining {
		b.data = append(b.data, raw[:remaining]...)
		b.overflow = true
	} else {
		b.data = append(b.data, raw...)
	}
	return n, nil
}
func resolveProbe(program, path string) (string, bool) {
	for _, directory := range strings.Split(path, ":") {
		candidate := directory + "/" + program
		if directory == "" {
			candidate = "./" + program
		}
		info, e := os.Stat(candidate)
		if e == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return candidate, true
		}
	}
	return "", false
}
func processOptions(ctx context.Context) Options {
	return Options{
		IsDir: func(path string) bool { info, e := os.Stat(path); return e == nil && info.IsDir() },
		Probe: func(program string, args, environment []string) (string, bool) {
			if ctx.Err() != nil {
				return "", false
			}
			path, _ := lookup(environment, "PATH")
			executable, ok := resolveProbe(program, path)
			if !ok {
				return "", false
			}
			command := exec.CommandContext(ctx, executable, args...)
			command.Env = append([]string(nil), environment...)
			// Exact argv, no shell, no inherited stdin, no stdout/stderr publication.
			// Honor owner cancellation and bound retained descendant pipe draining.
			command.WaitDelay = 250 * time.Millisecond
			output := &probeOutput{}
			command.Stdout = output
			if command.Run() != nil || output.overflow {
				return "", false
			}
			return string(output.data), true
		},
	}
}

// ApplyProcess derives effective PATH only after its caller has admitted the
// original spawn authority. It never mutates any captured sourceEnv slice or
// stored envelope/hash. Helpers and --version do not invoke this normal-boot API.
func ApplyProcess(ctx context.Context) error {
	if ctx == nil {
		return errors.New("daemon PATH bootstrap needs owning context")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	sourceEnv := os.Environ()
	effective := Augment(sourceEnv, processOptions(ctx))
	if e := ctx.Err(); e != nil {
		return e
	}
	before, hadBefore := lookup(sourceEnv, "PATH")
	after, hadAfter := lookup(effective, "PATH")
	if !hadAfter || hadBefore && before == after {
		return nil
	}
	return os.Setenv("PATH", after)
}
