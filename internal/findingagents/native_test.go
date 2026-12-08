package findingagents

import (
	"context"
	"errors"
	"os"
	"otto/internal/ownedcommand"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeCommands struct {
	output ownedcommand.Output
	err    error
	calls  []ownedcommand.Command
}

func (f *fakeCommands) Run(_ context.Context, c ownedcommand.Command) (ownedcommand.Output, error) {
	f.calls = append(f.calls, c)
	return f.output, f.err
}
func (f *fakeCommands) Close(context.Context) error { return nil }
func TestSourceVerifyRunnerNamesTargetsTimeoutAndEvidence(t *testing.T) {
	root := t.TempDir()
	if e := os.MkdirAll(filepath.Join(root, "crate/tests"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "crate/Cargo.toml"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	r := &fakeCommands{output: ownedcommand.Output{Stdout: []byte("test result: ok. 2 passed; 0 failed\n"), Stderr: []byte("test result: ok. 1 passed; 0 failed\n")}}
	h := NativeHost{o: NativeHostOptions{Runner: r}}
	evidence, e := h.Verify(context.Background(), root, "crate/tests/regression.rs::never_again")
	if e != nil || evidence != "3 tests passed" {
		t.Fatal(evidence, e)
	}
	c := r.calls[0]
	if c.Program != "cargo" || c.Dir != root || c.Timeout != 20*time.Minute || c.HardenGit || !reflect.DeepEqual(c.Args, []string{"test", "--manifest-path", "crate/Cargo.toml", "--test", "regression", "never_again"}) {
		t.Fatal(c)
	}
	r.output = ownedcommand.Output{Stdout: []byte("test result: ok. 0 passed; 0 failed")}
	if _, e = h.Verify(context.Background(), root, "name"); e == nil || !strings.Contains(e.Error(), "0 run") {
		t.Fatal(e)
	}
	r.output.ExitCode = 1
	if _, e = h.Verify(context.Background(), root, "name"); e == nil || e.Error() != "linked test `name` failed" {
		t.Fatal(e)
	}
	r.err = context.DeadlineExceeded
	if _, e = h.Verify(context.Background(), root, "name"); e == nil || e.Error() != "linked test timed out after 20m" {
		t.Fatal(e)
	}
	r.err = errors.New("no cargo")
	if _, e = h.Verify(context.Background(), root, "name"); e == nil || e.Error() != "could not run cargo test: no cargo" {
		t.Fatal(e)
	}
	count := len(r.calls)
	if _, e = h.Verify(context.Background(), root, "ui/test.spec.ts"); e == nil || len(r.calls) != count {
		t.Fatal(e, r.calls)
	}
}
func TestSourceNativeEvidenceFixedArgsLossyTrimAndFileSets(t *testing.T) {
	r := &fakeCommands{output: ownedcommand.Output{Stdout: []byte("  head\n")}}
	h := NativeHost{o: NativeHostOptions{Runner: r}}
	if head := h.Head(context.Background(), "/owned"); head == nil || *head != "head" {
		t.Fatal(head)
	}
	if got := r.calls[0]; got.Timeout != 0 || !got.HardenGit || !reflect.DeepEqual(got.Args, []string{"-C", "/owned", "rev-parse", "HEAD"}) {
		t.Fatal(got)
	}
	r.output.Stdout = []byte(" tests/z.rs\n src/main.rs\r\n tests/a.rs\n")
	files := h.TestFiles(context.Background(), "/owned")
	if !reflect.DeepEqual(files, []string{"tests/z.rs", "tests/a.rs"}) {
		t.Fatal(files)
	}
	r.output.ExitCode = 1
	if h.Head(context.Background(), "/owned") != nil || len(h.TestFiles(context.Background(), "/owned")) != 0 {
		t.Fatal("failed Git evidence accepted")
	}
}
