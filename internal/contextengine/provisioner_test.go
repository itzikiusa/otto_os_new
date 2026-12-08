package contextengine

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"otto/internal/workspacehttp"
	"otto/internal/workspaces"
)

func spawnWorkspace(extra string) workspaces.Workspace {
	return workspaces.Workspace{ID: "fixture-workspace", Settings: map[string]any{"context": map[string]any{"extra_context_md": extra, "include_memory": false}}}
}
func scopedDir(e *Engine, namespace, provider, cwd string) string {
	return filepath.Join(e.o.ContextRoot, "sessions", namespace, provider, EncodeCWD(cwd))
}
func TestSourcePreSpawnScopedBundleExtraContextAndProviderHome(t *testing.T) {
	e, l, cwd, defaultHome := engineFixture(t)
	writeFixture(t, filepath.Join(defaultHome, ".codex", "config.toml"), "default-account-fixture")
	if err := l.PutSkill("actual", "actual source skill"); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "named-home")
	scope := SpawnContext{Namespace: "session-01", ProviderHome: &home, ExtraContextMD: "\nproject text"}
	ws := spawnWorkspace("workspace text\n")
	injection := e.BeforeSpawn(context.Background(), ws, cwd, "codex", &scope)
	dir := scopedDir(e, scope.Namespace, "codex", cwd)
	raw, err := os.ReadFile(filepath.Join(dir, "CONTEXT.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "## Context\n\nworkspace text\n\n\n\nproject text") {
		t.Fatalf("exact extra join=%q", raw)
	}
	if !reflect.DeepEqual(injection.Env, [][2]string{{"CODEX_HOME", home}}) || len(injection.Args) < 3 || injection.Args[0] != "--add-dir="+dir {
		t.Fatalf("scoped injection=%+v", injection)
	}
	if _, err = os.Stat(filepath.Join(dir, "codex-home", "skills", "actual", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(filepath.Join(dir, "codex-home", "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("named account linked default home=%v", err)
	}
	if _, err = os.Stat(e.BundleDir("codex", cwd)); !os.IsNotExist(err) {
		t.Fatal("scoped provisioning overwrote ordinary bundle")
	}
	if len(ws.Settings.(map[string]any)["context"].(map[string]any)) != 2 {
		t.Fatal("workspace settings mutated")
	}
	if _, err = os.Stat(filepath.Join(cwd, "CONTEXT.md")); !os.IsNotExist(err) {
		t.Fatal("spawn mutated workspace")
	}
}
func TestSourceSafeComponentRejectsOnlySourceForbiddenNames(t *testing.T) {
	e, _, cwd, _ := engineFixture(t)
	ws := spawnWorkspace("base")
	for _, name := range []string{"", ".", "..", "a/b", `a\b`, "a\x00b", "../x"} {
		scope := SpawnContext{Namespace: name, ExtraContextMD: "must never materialize"}
		if got := e.BeforeSpawn(context.Background(), ws, cwd, "claude", &scope); len(got.Args) != 0 || len(got.Env) != 0 {
			t.Fatalf("invalid namespace %q injection=%+v", name, got)
		}
		if got := e.ResumeSession(cwd, "claude", &scope); len(got.Args) != 0 || len(got.Env) != 0 {
			t.Fatalf("invalid resume namespace %q injection=%+v", name, got)
		}
	}
	if _, err := os.Stat(e.o.ContextRoot); !os.IsNotExist(err) {
		t.Fatalf("invalid namespace wrote any bundle=%v", err)
	}
	for _, name := range []string{"a.png", "..inside", " leading space ", "namespace:one", "界", "%2f"} {
		scope := SpawnContext{Namespace: name}
		got := e.BeforeSpawn(context.Background(), ws, cwd, "agy", &scope)
		dir := scopedDir(e, name, "agy", cwd)
		if len(got.Args) != 1 || got.Args[0] != "--add-dir="+dir {
			t.Fatalf("valid source namespace %q rejected=%+v", name, got)
		}
		if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err != nil {
			t.Fatal(err)
		}
	}
}
func TestSourceResumeScopedReadsExistingBundleWithoutRematerializing(t *testing.T) {
	e, l, cwd, _ := engineFixture(t)
	ws := spawnWorkspace("old context")
	scope := SpawnContext{Namespace: "resume-scope"}
	if got := e.ResumeSession(cwd, "claude", &scope); len(got.Args) != 0 {
		t.Fatal("missing scope fabricated resume")
	}
	first := e.BeforeSpawn(context.Background(), ws, cwd, "claude", &scope)
	file := filepath.Join(scopedDir(e, scope.Namespace, "claude", cwd), "CONTEXT.md")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.PutSoul("new-soul", "unmaterialized change"); err != nil {
		t.Fatal(err)
	}
	if err = l.SetDefaultSoul("new-soul"); err != nil {
		t.Fatal(err)
	}
	resumed := e.ResumeSession(cwd, "claude", &scope)
	after, err := os.ReadFile(file)
	if err != nil || string(after) != string(before) || !reflect.DeepEqual(first, resumed) {
		t.Fatalf("resume rematerialized=%q %q %+v %+v %v", before, after, first, resumed, err)
	}
	// Ordinary nil scope is the existing source root, not sessions/<empty>.
	ordinary := e.BeforeSpawn(context.Background(), spawnWorkspace("ordinary"), cwd, "grok", nil)
	if len(ordinary.Args) != 1 || ordinary.Args[0] != "--rules="+filepath.Join(e.BundleDir("grok", cwd), "CONTEXT.md") {
		t.Fatal(ordinary)
	}
	if got := e.ResumeSession(cwd, "grok", nil); !reflect.DeepEqual(ordinary, got) {
		t.Fatalf("ordinary resume=%+v", got)
	}
}
func TestSourceScopedProvisionDoesNotMutateEngineRootAcrossConcurrentNamespaces(t *testing.T) {
	e, _, cwd, _ := engineFixture(t)
	root := e.o.ContextRoot
	ws := spawnWorkspace("shared")
	var wg sync.WaitGroup
	for _, namespace := range []string{"left", "right"} {
		wg.Add(1)
		go func(namespace string) {
			defer wg.Done()
			e.BeforeSpawn(context.Background(), ws, cwd, "claude", &SpawnContext{Namespace: namespace, ExtraContextMD: namespace})
		}(namespace)
	}
	wg.Wait()
	if e.o.ContextRoot != root {
		t.Fatal("shared context root mutated")
	}
	for _, namespace := range []string{"left", "right"} {
		raw, err := os.ReadFile(filepath.Join(scopedDir(e, namespace, "claude", cwd), "CONTEXT.md"))
		if err != nil || !strings.Contains(string(raw), "shared\n\n"+namespace) {
			t.Fatalf("namespace=%s raw=%s err=%v", namespace, raw, err)
		}
	}
}
func TestSourceHookPlanningFailureIsBestEffortAndWarned(t *testing.T) {
	e, _, cwd, _ := engineFixture(t)
	warnings := 0
	e.o.Warn = func(_ string, err error) {
		if err == nil {
			t.Error("nil warning")
		}
		warnings++
	}
	ws := workspaces.Workspace{Settings: map[string]any{"context": map[string]any{"include_repo_map": true, "include_memory": false}}}
	got := e.BeforeSpawn(context.Background(), ws, cwd, "claude", &SpawnContext{Namespace: "missing-map"})
	if len(got.Args) != 0 || len(got.Env) != 0 || warnings != 1 {
		t.Fatalf("best effort=%+v warnings=%d", got, warnings)
	}
	// Existing materialization configuration remains unchanged by the hook.
	cfg := workspacehttp.ConfigFromSettings(ws.Settings)
	if !cfg.IncludeRepoMap {
		t.Fatal("workspace config modified")
	}
}

func TestSourceHookFilesystemFailureKeepsNonSkippedBundleInjection(t *testing.T) {
	e, _, cwd, _ := engineFixture(t)
	blocked := filepath.Join(t.TempDir(), "file-not-directory")
	writeFixture(t, blocked, "fixture")
	e.o.ContextRoot = blocked
	warnings := 0
	e.o.Warn = func(_ string, err error) {
		if err != nil {
			warnings++
		}
	}
	scope := SpawnContext{Namespace: "session"}
	got := e.BeforeSpawn(context.Background(), spawnWorkspace("context"), cwd, "claude", &scope)
	want := []string{"--add-dir=" + scopedDir(e, scope.Namespace, "claude", cwd)}
	if !reflect.DeepEqual(got.Args, want) || len(got.Env) != 0 || warnings == 0 {
		t.Fatalf("source best effort injection=%+v warnings=%d", got, warnings)
	}
}
func TestSourceScopedCodexResumeHonorsNamedHomeAndStoredText(t *testing.T) {
	e, _, cwd, defaultHome := engineFixture(t)
	writeFixture(t, filepath.Join(defaultHome, ".codex", "config.toml"), "private-default-fixture")
	home := filepath.Join(t.TempDir(), "named")
	scope := SpawnContext{Namespace: "codex-session", ProviderHome: &home, ExtraContextMD: "stored project"}
	before := e.BeforeSpawn(context.Background(), spawnWorkspace("stored workspace"), cwd, "codex", &scope)
	file := filepath.Join(scopedDir(e, scope.Namespace, "codex", cwd), "CONTEXT.md")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	scope.ExtraContextMD = "not materialized by resume"
	after := e.ResumeSession(cwd, "codex", &scope)
	stored, err := os.ReadFile(file)
	if err != nil || !reflect.DeepEqual(before, after) || string(stored) != string(raw) || !reflect.DeepEqual(after.Env, [][2]string{{"CODEX_HOME", home}}) {
		t.Fatalf("codex resume=%+v file=%s err=%v", after, stored, err)
	}
	shadowConfig := filepath.Join(scopedDir(e, scope.Namespace, "codex", cwd), "codex-home", "config.toml")
	if _, err = os.Lstat(shadowConfig); !os.IsNotExist(err) {
		t.Fatalf("named scoped resume borrowed default config=%v", err)
	}
}
