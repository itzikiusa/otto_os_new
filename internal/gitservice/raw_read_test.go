package gitservice

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"testing"
	"time"
)

func TestReadRawCappedRejectsMutationAndInvalidCapacityBeforeProcess(t *testing.T) {
	g := New(t.TempDir(), Options{GitBinary: filepath.Join(t.TempDir(), "must-not-run")})
	defer g.Close()
	bad := [][]string{{"reset", "--hard"}, {"-c", "alias.read=!touch outside", "read"}, {"diff", "--output=outside"}, {"config", "user.name", "changed"}, {"ls-files", "--error-unmatch"}, {"--attr-source=untrusted", "ls-files", "--others", "--exclude-standard", "-z"}}
	for _, args := range bad {
		_, e := g.ReadRawCapped(context.Background(), args, 10)
		var p core.Error
		if !errors.As(e, &p) || p.Kind != core.Invalid {
			t.Fatal(args, e)
		}
	}
	valid := []string{"config", "--get-regexp", `^filter\.`}
	for _, cap := range []int{-1, 8*1024*1024 + 1} {
		if _, e := g.ReadRawCapped(context.Background(), valid, cap); e == nil {
			t.Fatal("invalid capacity accepted", cap)
		}
	}
}
func TestReadRawCappedPrivateProcessPreservesBytesExitZeroProbeAndBudget(t *testing.T) {
	if os.Getenv("OTTO_GIT_RAW_NATIVE") != "1" {
		t.Skip("root-only actual owned shell fixture")
	}
	root := t.TempDir()
	script := filepath.Join(root, "private-raw-fixture")
	if e := os.WriteFile(script, []byte("#!/bin/sh\n[ \"$GIT_OPTIONAL_LOCKS\" = 0 ] || exit 92\nsleep 0.05\nprintf '\\377raw'\nexit 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	g := New(root, Options{GitBinary: script, LocalTimeout: time.Millisecond})
	defer g.Close()
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "HEAD", "--"}
	got, e := g.ReadRawCapped(context.Background(), args, 100)
	if e != nil || got.ExitCode != 1 || got.Cut || string(got.Stdout) != string([]byte{255, 'r', 'a', 'w'}) {
		t.Fatal(got, e)
	}
	for _, cap := range []int{0, 2} {
		got, e := g.ReadRawCapped(context.Background(), args, cap)
		if e != nil || len(got.Stdout) != cap || !got.Cut || got.ExitCode == 0 {
			t.Fatal(cap, got, e)
		}
	}
}

func TestGoalRawReadRetainsSourceLiteralBaseValidation(t *testing.T) {
	for _, base := range []string{"HEAD\nodd", "HEAD\rodd", "HEAD\x00odd", " -literal"} {
		args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", base, "--"}
		if !goalReadArguments(args) {
			t.Fatal("source literal base rejected before Git/spawn error", base)
		}
	}
	for _, base := range []string{"-literal", "--output=outside"} {
		if goalReadArguments([]string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", base, "--"}) {
			t.Fatal("option accepted", base)
		}
	}
}
