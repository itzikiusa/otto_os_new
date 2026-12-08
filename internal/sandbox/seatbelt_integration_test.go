//go:build darwin && seatbelt_integration

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This explicit native gate never probes the real home or runs user agents.
// Place fixtures outside the OS temp grants: a temp-backed fake HOME would
// otherwise be writable through the source's legitimate toolchain temp grant.
func nativeScratch(t *testing.T) string {
	t.Helper()
	if !IsSupported() {
		t.Fatal("explicit Seatbelt integration gate requires sandbox-exec")
	}
	root, err := os.MkdirTemp(".", ".seatbelt-native-")
	if err != nil {
		t.Fatal(err)
	}
	root = canonicalizeLenient(root)
	t.Cleanup(func() {
		if e := os.RemoveAll(root); e != nil {
			t.Error(e)
		}
	})
	return root
}
func nativeFile(t *testing.T, path string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte("synthetic fixture\n"), 0600); e != nil {
		t.Fatal(e)
	}
}
func shellQuote(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'" }
func nativeRun(t *testing.T, p Policy, script string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	program, args := p.Wrap("/bin/sh", []string{"-c", script})
	command := exec.CommandContext(ctx, program, args...)
	command.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent-otto-seatbelt-test-home"}
	output, e := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("sandbox fixture timeout: %v %s", ctx.Err(), output)
	}
	t.Logf("sandbox command exit=%v output=%s", e, output)
	return e == nil
}
func nativeWrite(t *testing.T, p Policy, path string, want bool) {
	t.Helper()
	script := "mkdir -p " + shellQuote(filepath.Dir(path)) + " && printf fixture > " + shellQuote(path)
	if got := nativeRun(t, p, script); got != want {
		t.Fatalf("write %s=%t want %t", path, got, want)
	}
}
func nativeRead(t *testing.T, p Policy, path string, want bool) {
	t.Helper()
	if got := nativeRun(t, p, "cat "+shellQuote(path)+" >/dev/null"); got != want {
		t.Fatalf("read %s=%t want %t", path, got, want)
	}
}

func TestNativeSeatbeltBasicWritesAndOutsideReads(t *testing.T) {
	root := nativeScratch(t)
	inside, outside := filepath.Join(root, "inside"), filepath.Join(root, "outside")
	nativeFile(t, filepath.Join(outside, "notes"))
	if e := os.MkdirAll(inside, 0700); e != nil {
		t.Fatal(e)
	}
	p := Policy{WritableRoots: []string{inside}, Network: None}
	if !nativeRun(t, p, "printf alive") {
		t.Fatal("profile rejected")
	}
	nativeWrite(t, p, filepath.Join(inside, "ok"), true)
	nativeWrite(t, p, filepath.Join(outside, "denied"), false)
	nativeRead(t, p, filepath.Join(outside, "notes"), true)
}

func TestNativeSeatbeltDataDesignAccountsAndGitMetadata(t *testing.T) {
	root := nativeScratch(t)
	home, data, cwd := filepath.Join(root, "home"), filepath.Join(root, "Otto.v2 Data"), filepath.Join(root, "project")
	own := filepath.Join(data, "provider-accounts/own")
	git := filepath.Join(cwd, ".git")
	for _, path := range []string{filepath.Join(home, "placeholder"), filepath.Join(git, "HEAD"), filepath.Join(data, "bin/ottod"), filepath.Join(data, "otto.db.before-x.bak"), filepath.Join(data, "secrets.json"), filepath.Join(data, "logs/ottod.log"), filepath.Join(own, "auth.json"), filepath.Join(data, "provider-accounts/other/auth.json"), filepath.Join(data, "design/A1/work/index.html"), filepath.Join(data, "design/blobs/work/blob"), filepath.Join(data, "design/A1/variants/v/index.html")} {
		nativeFile(t, path)
	}
	p := ForAgent(cwd, home, data, []string{git, own}, Full)
	for _, path := range []string{filepath.Join(data, "bin/ottod"), filepath.Join(data, "otto.db"), filepath.Join(data, "design/blobs/work/blob"), filepath.Join(data, "design/A1/variants/v/index.html"), filepath.Join(git, "config"), filepath.Join(git, "hooks/pre-commit"), filepath.Join(git, "worktrees/w/gitdir"), filepath.Join(own, "config.toml")} {
		nativeWrite(t, p, path, false)
	}
	for _, path := range []string{filepath.Join(data, "secrets.json"), filepath.Join(data, "otto.db.before-x.bak"), filepath.Join(data, "logs/ottod.log"), filepath.Join(data, "provider-accounts/other/auth.json")} {
		nativeRead(t, p, path, false)
	}
	nativeRead(t, p, filepath.Join(data, "bin/ottod"), true)
	nativeRead(t, p, filepath.Join(own, "auth.json"), true)
	for _, path := range []string{filepath.Join(data, "workflow-context/step.md"), filepath.Join(data, "design/A1/work/index.html"), filepath.Join(own, "sessions/s.jsonl"), filepath.Join(git, "refs/heads/fixture"), filepath.Join(cwd, "notes")} {
		nativeWrite(t, p, path, true)
	}
}

func TestNativeSeatbeltHomeStatesSymlinksReadonlyAndShadow(t *testing.T) {
	root := nativeScratch(t)
	home, cwd, data := filepath.Join(root, "home"), filepath.Join(root, "project"), filepath.Join(root, "Otto")
	real := filepath.Join(root, "dotfiles/claude")
	for _, d := range []string{home, cwd, real, filepath.Join(home, ".codex"), filepath.Join(home, ".gemini"), filepath.Join(home, ".config"), filepath.Join(home, "Library/Caches")} {
		if e := os.MkdirAll(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(real, filepath.Join(home, ".claude")); e != nil {
		t.Fatal(e)
	}
	nativeFile(t, filepath.Join(home, ".ssh/id_fixture"))
	nativeFile(t, filepath.Join(home, "notes"))
	p := ForAgent(cwd, home, data, nil, Full)
	for _, rel := range []string{".claude/settings.local.json", ".claude/hooks/x.sh", ".claude/skills/s/SKILL.md", ".claude/x.py", ".codex/config.toml", ".codex/packages/bin/codex", ".gemini/config/mcp_config.json", ".config/direnv/direnvrc", ".npm/_npx/code", "Library/Caches/untrusted/code", ".otto/context/claude/x/settings.json"} {
		nativeWrite(t, p, filepath.Join(home, rel), false)
	}
	for _, rel := range []string{".claude/projects/p/s.jsonl", ".claude/history.jsonl", ".claude/daemon/dispatch/s", ".codex/auth.json", ".codex/vendor_imports/cache.json", ".gemini/config/projects/p.json", ".config/configstore/notifier.json"} {
		nativeWrite(t, p, filepath.Join(home, rel), true)
	}
	nativeRead(t, p, filepath.Join(home, ".ssh/id_fixture"), true)
	readonly := p.HardenReadOnly(cwd, home)
	nativeRead(t, readonly, filepath.Join(home, ".ssh/id_fixture"), false)
	nativeRead(t, readonly, filepath.Join(home, "notes"), true)
	for _, path := range []string{filepath.Join(cwd, "CLAUDE.md"), filepath.Join(cwd, "AGENTS.md"), filepath.Join(cwd, ".claude/skills/s/SKILL.md"), filepath.Join(home, ".claude/projects/p/memory/MEMORY.md")} {
		nativeWrite(t, readonly, path, false)
	}
	nativeWrite(t, readonly, filepath.Join(cwd, "notes.md"), true)
	shadow := filepath.Join(home, ".otto/context/codex/x/codex-home")
	if e := os.MkdirAll(shadow, 0700); e != nil {
		t.Fatal(e)
	}
	shadowPolicy := p.AllowProviderHome(shadow)
	nativeWrite(t, shadowPolicy, filepath.Join(shadow, "sessions/s.jsonl"), true)
	nativeWrite(t, shadowPolicy, filepath.Join(shadow, "auth.json"), true)
	for _, rel := range []string{"config.toml", "AGENTS.md", "skills/s/SKILL.md", "x.sh"} {
		nativeWrite(t, shadowPolicy, filepath.Join(shadow, rel), false)
	}
}
