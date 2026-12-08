package httpapi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"
)

// File-only command preparation: no Start, Run, installed CLI, socket or env mutation.
func TestPluginCodexCapturedBinaryAndChildPATHWithoutLaunch(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(bin, "private-codex")
	if err := os.WriteFile(executable, nil, 0700); err != nil {
		t.Fatal(err)
	}
	supplied := []string{"PATH=" + bin, "CODEX_BIN=private-codex", "PRIVATE_INPUT=selected"}
	environment, binary := (HeadlessAgents{Env: supplied}).codexEnvironment()
	supplied[1] = "CODEX_BIN=poison"
	if binary != "private-codex" || environment[1] != "CODEX_BIN=private-codex" {
		t.Fatal("captured selection lost", binary, environment)
	}
	cmd, err := prepareCodexCommand(context.Background(), binary, []string{"exec", "--", "--free prompt"}, root, environment)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != executable || cmd.Args[0] != binary || cmd.Dir != root || cmd.WaitDelay != time.Second {
		t.Fatalf("command contract lost: %#v", cmd)
	}
	want := append([]string{}, environment...)
	environment[2] = "PRIVATE_INPUT=changed"
	if !reflect.DeepEqual(cmd.Env, want) {
		t.Fatal("command environment not defensively captured", cmd.Env)
	}
	if cmd.Process != nil {
		t.Fatal("preparation launched a child")
	}
}
func TestPluginCodexCapturedEmptyAndRelativePATHAndEmptyCwd(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "private-codex")
	if err := os.WriteFile(executable, nil, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"PATH=", "PATH=."} {
		cmd, err := prepareCodexCommand(context.Background(), "private-codex", nil, root, []string{path})
		if err != nil || cmd.Path != root+"/./private-codex" {
			t.Fatalf("child-relative PATH spelling lost: %#v %v", cmd, err)
		}
	}
	if cmd, err := prepareCodexCommand(context.Background(), executable, nil, "", []string{}); cmd != nil || !errors.Is(err, syscall.ENOENT) {
		t.Fatal("empty source cwd silently inherited daemon cwd", cmd, err)
	}
	if err := os.Chmod(executable, 0600); err != nil {
		t.Fatal(err)
	}
	if cmd, err := prepareCodexCommand(context.Background(), "private-codex", nil, root, []string{"PATH="}); cmd != nil || !errors.Is(err, syscall.EACCES) {
		t.Fatal("non-executable candidate admitted", cmd, err)
	}
}
func TestPluginCodexCapturedSelectionKeepsOverrideAndExplicitEmptyEnvironment(t *testing.T) {
	environment, binary := (HeadlessAgents{Env: []string{}, CodexBinary: "./explicit"}).codexEnvironment()
	if environment == nil || len(environment) != 0 || binary != "./explicit" {
		t.Fatal("explicit empty environment/override lost", environment, binary)
	}
	_, binary = (HeadlessAgents{Env: []string{"CODEX_BIN=  "}}).codexEnvironment()
	if binary != "codex" {
		t.Fatal("source blank override fallback lost", binary)
	}
}
