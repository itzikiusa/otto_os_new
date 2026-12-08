//go:build (darwin || linux) && cgo

package pty

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/core"
)

func fixture(t *testing.T, script string, cols, rows uint16) *Handle {
	t.Helper()
	dir := t.TempDir()
	h, err := SpawnSized(CommandSpec{Program: "/bin/sh", Args: []string{"-c", script}, CWD: &dir}, cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if _, err := h.Wait(ctx); err != nil {
			t.Error(err)
		}
	})
	return h
}
func waitTail(t *testing.T, h *Handle, needle string) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if strings.Contains(string(h.Scrollback(10000)), needle) {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("missing %q in PTY output %q", needle, h.Scrollback(10000))
		case <-tick.C:
		}
	}
}

func TestRealPTYInputOutputExitAndOwnedTemporaryCWD(t *testing.T) {
	h := fixture(t, `stty -echo; printf 'READY\n'; IFS= read -r line; printf 'GOT:%s\n' "$line"; exit 7`, 80, 24)
	if h.PID() <= 0 || h.SpawnSeq() == 0 || h.HasExited() {
		t.Fatal("missing live child identity")
	}
	waitTail(t, h, "READY")
	sub := h.Subscribe()
	defer sub.Close()
	if err := h.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var output strings.Builder
	for !strings.Contains(output.String(), "GOT:hello") {
		data, err := sub.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		output.Write(data)
	}
	code, err := h.Wait(ctx)
	if err != nil || code != 7 || !h.HasExited() {
		t.Fatal(code, err)
	}
	select {
	case <-h.OutputClosed():
	case <-ctx.Done():
		t.Fatal("reader never reached EOF")
	}
	if h.Uptime() <= 0 || h.LastOutputAt().IsZero() {
		t.Fatal("missing clocks")
	}
	if err := h.Kill(); err != nil {
		t.Fatal("kill after reaping must be harmless", err)
	}
}

func TestRealPTYResizeAndSpawnFallback(t *testing.T) {
	h := fixture(t, `stty -echo; printf 'READY\n'; while IFS= read -r line; do case "$line" in size) stty size;; quit) exit 0;; esac; done`, 0, 0)
	waitTail(t, h, "READY")
	if c, r := h.Size(); c != 80 || r != 24 {
		t.Fatalf("spawn fallback=%dx%d", c, r)
	}
	if err := h.Resize(100, 40); err != nil {
		t.Fatal(err)
	}
	if err := h.WriteAsync(context.Background(), []byte("size\n"), time.Second); err != nil {
		t.Fatal(err)
	}
	waitTail(t, h, "40 100")
	if c, r := h.Size(); c != 100 || r != 40 {
		t.Fatalf("resize=%dx%d", c, r)
	}
	if err := h.Resize(1, 24); err == nil {
		t.Fatal("unsafe live resize accepted")
	}
	if c, r := h.Size(); c != 100 || r != 40 {
		t.Fatal("invalid resize changed grid")
	}
	if err := h.Write([]byte("quit\n")); err != nil {
		t.Fatal(err)
	}
}

func TestPTYEnvironmentInheritanceDefaultsOverridesAndHolderMarker(t *testing.T) {
	for _, key := range []string{"TERM", "COLORTERM", "LANG"} {
		old, present := os.LookupEnv(key)
		os.Unsetenv(key)
		t.Cleanup(func() {
			if present {
				os.Setenv(key, old)
			} else {
				os.Unsetenv(key)
			}
		})
	}
	t.Setenv("OTTO_PTY_HOLDER", "1")
	dir := t.TempDir()
	h, err := Spawn(CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf 'ENV:%s|%s|%s|%s\n' "$TERM" "$COLORTERM" "$LANG" "${OTTO_PTY_HOLDER-unset}"`}, CWD: &dir, Env: [][2]string{{"TERM", "explicit-term"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	waitTail(t, h, "ENV:explicit-term|truecolor|en_US.UTF-8|unset")
}

func TestKillEscalatesPastIgnoredHUPAndIsIdempotent(t *testing.T) {
	clock := newOwnedPTYClock()
	defer clock.close()
	dir := t.TempDir()
	h, spawnErr := SpawnSized(CommandSpec{Program: "/bin/sh", Args: []string{"-c", `trap '' HUP; trap 'exit 15' TERM; printf 'READY\n'; while :; do IFS= read -r line; done`}, CWD: &dir, KillTimerSource: clock.timer}, 80, 24)
	if spawnErr != nil {
		t.Fatal(spawnErr)
	}
	defer func() {
		clock.close()
		h.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if _, err := h.Wait(ctx); err != nil {
			t.Error(err)
		}
	}()
	waitTail(t, h, "READY")
	started := clock.current()
	if err := h.Kill(); err != nil {
		t.Fatal(err)
	}
	if h.HasExited() {
		t.Fatal("HUP was not ignored before source grace")
	}
	clock.advanceGrace(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	code, err := h.Wait(ctx)
	if err != nil || code != 15 {
		t.Fatal(code, err)
	}
	if clock.current().Sub(started) < KillGrace {
		t.Fatal("TERM sent before source HUP grace")
	}
	if err := h.Kill(); err != nil {
		t.Fatal(err)
	}
}

func TestRevokedQueuedPTYInputIsForbidden(t *testing.T) {
	h := fixture(t, `stty -echo; printf 'READY\n'; while IFS= read -r line; do printf 'GOT:%s\n' "$line"; done`, 80, 24)
	waitTail(t, h, "READY")
	auth := NewInputAuthorization()
	auth.Revoke()
	err := h.WriteAsyncAuthorized(context.Background(), []byte("must-not-reach\n"), time.Second, auth)
	var typed core.Error
	if !errors.As(err, &typed) || typed.Kind != core.Forbidden || typed.Detail != "terminal control changed" {
		t.Fatal(err)
	}
	if err := h.Write([]byte("fresh\n")); err != nil {
		t.Fatal(err)
	}
	waitTail(t, h, "GOT:fresh")
	if strings.Contains(string(h.Scrollback(100)), "must-not-reach") {
		t.Fatal("revoked input reached PTY")
	}
}

func TestSpawnFailurePreservesSourceProgramPrefix(t *testing.T) {
	program := t.TempDir() + "/missing-program"
	handle, err := Spawn(CommandSpec{Program: program})
	if handle != nil {
		handle.Close()
		t.Fatal("missing program produced a live handle")
	}
	var typed core.Error
	if !errors.As(err, &typed) || typed.Kind != core.Internal || !strings.HasPrefix(typed.Detail, "spawn "+program+": ") {
		t.Fatalf("source spawn prefix missing: %v", err)
	}
}

func TestSpawnUsesChildPATHAndSourceHomeFallback(t *testing.T) {
	home := t.TempDir()
	name := "otto-disposable-pty-fixture"
	if err := os.WriteFile(home+"/"+name, []byte("#!/bin/sh\nprintf 'CWD:%s\\n' \"$PWD\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	invalid := home + "/missing-cwd"
	for _, tc := range []struct {
		name string
		cwd  *string
	}{{"nil", nil}, {"invalid", &invalid}, {"valid", &home}} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := Spawn(CommandSpec{Program: name, CWD: tc.cwd, Env: [][2]string{{"PATH", home}, {"HOME", home}}})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			// Darwin /var is commonly a symlink to /private/var; compare the shell's
			// physical working directory to its own expected-directory normalization.
			waitTail(t, h, "CWD:")
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			code, err := h.Wait(ctx)
			if err != nil || code != 0 {
				t.Fatal(code, err)
			}
			if !strings.Contains(string(h.Scrollback(100)), "CWD:"+home+"\r\n") {
				physical, err := filepath.EvalSymlinks(home)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(h.Scrollback(100)), "CWD:"+physical+"\r\n") {
					t.Fatalf("wrong working directory: %q", h.Scrollback(100))
				}
			}
		})
	}
}

func TestSpawnPreservesPhysicalSymlinkParentCWD(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(root+"/physical/nested", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root+"/physical/nested", root+"/link"); err != nil {
		t.Fatal(err)
	}
	cwd := root + "/link/.."
	h, err := Spawn(CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf 'CWD:%s\n' "$(pwd -P)"`}, CWD: &cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	code, err := h.Wait(ctx)
	if err != nil || code != 0 {
		t.Fatal(code, err)
	}
	select {
	case <-h.OutputClosed():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	expected, err := filepath.EvalSymlinks(root + "/physical")
	if err != nil {
		t.Fatal(err)
	}
	if output := string(h.Scrollback(10)); !strings.Contains(output, "CWD:"+expected+"\r\n") {
		t.Fatalf("source physical CWD %q lost through lexical cleaning: %q", expected, output)
	}
}

func TestPTYMissingShellDefaultsFromAccountButExplicitValuesSurvive(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value *string
	}{{"missing", nil}, {"explicit-empty", func() *string { s := ""; return &s }()}, {"explicit-invalid", func() *string { s := "/otto-disposable-missing-shell"; return &s }()}} {
		t.Run(tc.name, func(t *testing.T) {
			old, present := os.LookupEnv("SHELL")
			os.Unsetenv("SHELL")
			defer func() {
				if present {
					os.Setenv("SHELL", old)
				} else {
					os.Unsetenv("SHELL")
				}
			}()
			dir := t.TempDir()
			spec := CommandSpec{Program: "/usr/bin/env", CWD: &dir}
			if tc.value != nil {
				spec.Env = append(spec.Env, [2]string{"SHELL", *tc.value})
			}
			h, err := Spawn(spec)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if code, err := h.Wait(ctx); err != nil || code != 0 {
				t.Fatal(code, err)
			}
			select {
			case <-h.OutputClosed():
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			found := false
			value := ""
			for _, line := range strings.Split(string(h.Scrollback(10000)), "\n") {
				if strings.HasPrefix(line, "SHELL=") {
					found = true
					value = strings.TrimSuffix(strings.TrimPrefix(line, "SHELL="), "\r")
				}
			}
			if !found {
				t.Fatal("source missing-SHELL account default absent")
			}
			if tc.value != nil {
				if value != *tc.value {
					t.Fatalf("source explicit SHELL overwritten: %q != %q", value, *tc.value)
				}
			} else if value == "" {
				t.Fatal("source account-shell default is empty")
			}
		})
	}
}
