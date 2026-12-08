//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMutationModeUsesLiteralPathsAndPreservesCommitSemantics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "otto-plugin-git")
	build := exec.CommandContext(ctx, "go", "build", "-p", "2", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build worker: %v\n%s", err, out)
	}
	repo := t.TempDir()
	env := append(os.Environ(), "HOME="+repo, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=author@example.test", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=commit@example.test")
	git := func(args ...string) string {
		t.Helper()
		command := exec.CommandContext(ctx, "git", args...)
		command.Dir, command.Env = repo, env
		out, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	type output struct {
		Capabilities []string `json:"capabilities"`
		Outcome      string   `json:"outcome"`
		SHA          string   `json:"sha"`
		Code         *int     `json:"code"`
		Stdout       *string  `json:"stdout"`
		Stderr       *string  `json:"stderr"`
	}
	invoke := func(mutate bool, fields map[string]any) (output, string) {
		t.Helper()
		fields["path"] = repo
		var wire bytes.Buffer
		if err := json.NewEncoder(&wire).Encode(map[string]any{"version": 1, "input": fields}); err != nil {
			t.Fatal(err)
		}
		var args []string
		if mutate {
			args = []string{"--mutations"}
		}
		worker := exec.CommandContext(ctx, binary, args...)
		worker.Env, worker.Stdin = env, &wire
		raw, err := worker.Output()
		if err != nil {
			t.Fatalf("worker %s: %v (%s)", fields["operation"], err, raw)
		}
		var reply struct {
			Version int    `json:"version"`
			Output  output `json:"output"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Version != 1 {
			t.Fatalf("invalid reply %q: %v", raw, err)
		}
		return reply.Output, reply.Error
	}
	apply := func(fields map[string]any) output {
		t.Helper()
		out, err := invoke(true, fields)
		if err != "" || out.Outcome != "applied" {
			t.Fatalf("expected applied %s: %+v, error %q", fields["operation"], out, err)
		}
		return out
	}
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, path), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "--quiet", "--initial-branch=fixture", "--template=")
	write("item[x].txt", "literal\n")
	write("itemx.txt", "ordinary\n")
	paths := []string{"item[x].txt"}
	if out, err := invoke(true, map[string]any{"operation": "capabilities"}); err != "" || strings.Join(out.Capabilities, ",") != "stage,unstage,commit,stage_hunk,unstage_hunk,discard_hunk,create_branch,rename_branch,checkout,stash_save,stash_apply,stash_pop_sha,create_tag,delete_tag,create_annotated_tag" {
		t.Fatalf("unexpected capabilities %+v, error %q", out, err)
	}
	if _, err := invoke(false, map[string]any{"operation": "stage", "paths": paths}); err == "" || git("diff", "--cached", "--name-only") != "" {
		t.Fatal("read worker accepted a write")
	}
	apply(map[string]any{"operation": "stage", "paths": paths})
	if staged := git("diff", "--cached", "--name-only"); staged != "item[x].txt" {
		t.Fatalf("stage matched more than the literal path: %q", staged)
	}
	apply(map[string]any{"operation": "unstage", "paths": paths, "unborn": true})
	if staged := git("diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("unborn unstage left %q", staged)
	}
	apply(map[string]any{"operation": "stage", "paths": []string{"item[x].txt", "itemx.txt"}})
	first := apply(map[string]any{"operation": "commit", "message": "fixture subject", "sign": false, "hooks": "disabled"})
	if first.SHA == "" || first.SHA != git("rev-parse", "HEAD") {
		t.Fatalf("unexpected commit SHA %q", first.SHA)
	}
	write("item[x].txt", "new literal\n")
	write("itemx.txt", "new ordinary\n")
	apply(map[string]any{"operation": "stage", "paths": []string{"item[x].txt", "itemx.txt"}})
	apply(map[string]any{"operation": "unstage", "paths": paths})
	if staged := git("diff", "--cached", "--name-only"); staged != "itemx.txt" {
		t.Fatalf("existing-HEAD unstage left %q", staged)
	}
	if err := os.Mkdir(filepath.Join(repo, "fixture-hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "fixture-hooks", "pre-commit"), []byte("#!/bin/sh\necho fixture-hook-rejected >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	git("config", "core.hooksPath", "fixture-hooks")
	failed, envelope := invoke(true, map[string]any{"operation": "commit", "amend": true, "hooks": "configured"})
	if envelope != "" || failed.Outcome != "exited" || failed.Code == nil || *failed.Code == 0 ||
		failed.Stdout == nil || failed.Stderr == nil || !strings.Contains(*failed.Stderr, "fixture-hook-rejected") || git("rev-parse", "HEAD") != first.SHA {
		t.Fatalf("expected exact unsuccessful Git exit, got %+v, error %q", failed, envelope)
	}
	amended := apply(map[string]any{"operation": "commit", "amend": true, "hooks": "disabled"})
	if amended.SHA != git("rev-parse", "HEAD") || amended.SHA == first.SHA || git("log", "-1", "--format=%s") != "fixture subject" {
		t.Fatalf("amend did not retain the previous message, original %s, amended %s", first.SHA, amended.SHA)
	}
	git("branch", "fixture-checkout")
	if _, err := invoke(false, map[string]any{"operation": "checkout", "branch": "fixture-checkout"}); err == "" {
		t.Fatal("read worker accepted checkout")
	}
	apply(map[string]any{"operation": "checkout", "branch": "fixture-checkout"})
	if head := git("symbolic-ref", "HEAD"); head != "refs/heads/fixture-checkout" {
		t.Fatalf("checkout did not update HEAD: %q", head)
	}

	tag := "fixture/local"
	if _, err := invoke(false, map[string]any{"operation": "create_tag", "name": tag, "sha": amended.SHA}); err == "" {
		t.Fatal("read worker accepted a local tag mutation")
	}
	for _, fields := range []map[string]any{
		{"operation": "create_tag", "name": tag, "sha": "HEAD"},
		{"operation": "create_tag", "name": tag, "sha": amended.SHA, "message": "annotated"},
		{"operation": "delete_tag", "name": tag, "sha": amended.SHA},
	} {
		if _, err := invoke(true, fields); err == "" {
			t.Fatalf("worker accepted unsupported local tag input: %v", fields)
		}
	}
	signer := filepath.Join(repo, "fixture-signer")
	if err := os.WriteFile(signer, []byte("#!/bin/sh\nprintf called > unexpected-signer\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	git("config", "gpg.program", signer)
	git("config", "tag.gpgsign", "true")
	git("config", "tag.forceSignAnnotated", "true")
	apply(map[string]any{"operation": "create_tag", "name": tag, "sha": amended.SHA})
	if typ := git("cat-file", "-t", "refs/tags/"+tag); typ != "commit" {
		t.Fatalf("expected lightweight tag on commit, got %q", typ)
	}
	if value := git("rev-parse", "refs/tags/"+tag); value != amended.SHA {
		t.Fatalf("tag pointed at %q, expected %q", value, amended.SHA)
	}
	if _, err := os.Stat(filepath.Join(repo, "unexpected-signer")); !os.IsNotExist(err) {
		t.Fatalf("worker invoked a configured signer: %v", err)
	}
	duplicate, envelope := invoke(true, map[string]any{"operation": "create_tag", "name": tag, "sha": amended.SHA})
	if envelope != "" || duplicate.Outcome != "exited" || duplicate.Stderr == nil ||
		!strings.Contains(*duplicate.Stderr, "already exists") {
		t.Fatalf("expected settled duplicate-tag failure, got %+v, error %q", duplicate, envelope)
	}
	apply(map[string]any{"operation": "delete_tag", "name": tag})
	if value := git("tag", "--list", tag); value != "" {
		t.Fatalf("tag still exists after deletion: %q", value)
	}
}
