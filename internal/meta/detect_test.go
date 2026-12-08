package meta

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type runCall struct {
	program   string
	args      []string
	nullInput bool
	timeout   time.Duration
}
type fakeRunner struct {
	calls []runCall
	run   func(string, []string) ([]byte, error)
}

func (f *fakeRunner) Run(ctx context.Context, program string, args []string, nullInput bool) ([]byte, error) {
	deadline, _ := ctx.Deadline()
	f.calls = append(f.calls, runCall{program, args, nullInput, time.Until(deadline)})
	return f.run(program, args)
}

func TestCustomProviderDetectionUsesConfiguredExecutableWithoutVersionCommand(t *testing.T) {
	runner := &fakeRunner{run: func(program string, args []string) ([]byte, error) {
		if program == "which" && args[0] == "/bin/sh" {
			return []byte("/bin/sh\n"), nil
		}
		return nil, errors.New("missing")
	}}
	d := NewDetector(runner, host().LookupEnv)
	ready := d.Detect(context.Background(), "custom-agent", "/bin/sh")
	if !ready.Found || ready.Name != "custom-agent" || ready.Version != nil || len(runner.calls) != 1 || runner.calls[0].program != "which" {
		t.Fatal(ready, runner.calls)
	}
	missing := d.Detect(context.Background(), "custom-agent", "/nonexistent/agent")
	if missing.Found || missing.Version != nil || len(runner.calls) != 2 {
		t.Fatal(missing, runner.calls)
	}
}

func TestBuiltinVersionFirstLineAndAliasFallbackArguments(t *testing.T) {
	runner := &fakeRunner{run: func(program string, args []string) ([]byte, error) {
		if program == "which" {
			return nil, errors.New("not on PATH")
		}
		if program == "/bin/test-shell" {
			return nil, nil
		}
		if program == "my-claude" {
			return []byte("  version 1.2  \nignored\n"), nil
		}
		return nil, errors.New("unexpected")
	}}
	d := NewDetector(runner, host().LookupEnv)
	got := d.Detect(context.Background(), "claude", "my-claude")
	if !got.Found || got.Version == nil || *got.Version != "version 1.2" || len(runner.calls) != 3 {
		t.Fatal(got, runner.calls)
	}
	if !reflect.DeepEqual(runner.calls[1].args, []string{"-ilc", `command -v "$1" >/dev/null`, "otto-probe", "my-claude"}) || !runner.calls[1].nullInput {
		t.Fatal("shell argument injection boundary", runner.calls)
	}
	if runner.calls[0].timeout <= 0 || runner.calls[0].timeout > 2*time.Second || runner.calls[1].timeout > 5*time.Second || runner.calls[2].timeout > 2*time.Second {
		t.Fatal("source timeout caps", runner.calls)
	}
	runner.calls = nil
	got = d.Detect(context.Background(), "claude", "claude")
	if got.Found || len(runner.calls) != 1 {
		t.Fatal("plain builtin must not launch shell fallback", got, runner.calls)
	}
}

func TestVersionFailureAndEmptyFirstLineRemainNull(t *testing.T) {
	for _, output := range []string{"", "\nsecond line", "   \nsecond line"} {
		runner := &fakeRunner{run: func(program string, args []string) ([]byte, error) {
			if program == "which" {
				return nil, nil
			}
			return []byte(output), nil
		}}
		got := NewDetector(runner, host().LookupEnv).Detect(context.Background(), "git", "git")
		if !got.Found || got.Version != nil {
			t.Fatal(got)
		}
	}
	runner := &fakeRunner{run: func(program string, args []string) ([]byte, error) {
		if program == "which" {
			return nil, nil
		}
		return nil, errors.New("version failed")
	}}
	got := NewDetector(runner, host().LookupEnv).Detect(context.Background(), "codex", "codex")
	if !got.Found || got.Version != nil {
		t.Fatal(got)
	}
}

func TestPathResolutionChecksExecutableFilesAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "agent")
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(executable, []byte("not executed"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("not executable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if !ResolvesOnPath(executable, dir) || !ResolvesOnPath("agent", dir) || !ResolvesOnPath("link", dir) || ResolvesOnPath(plain, dir) || ResolvesOnPath(dir, dir) || ResolvesOnPath("absent", dir) {
		t.Fatal("filesystem resolution")
	}
	program, args := ShellWrapped("alias", []string{"safe ; $(do-not-execute)"}, func(string) (string, bool) { return "   ", true })
	if program != "/bin/zsh" || !strings.Contains(args[1], `"$@"`) || args[3] != "safe ; $(do-not-execute)" {
		t.Fatal("shell fallback/positional arguments", program, args)
	}
}
