package contextengine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/workspacehttp"
)

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(body), 0644); e != nil {
		t.Fatal(e)
	}
}
func engineFixture(t *testing.T) (*Engine, *Library, string, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	lib := NewLibrary(filepath.Join(root, "library"))
	env := func(key string) (string, bool) {
		if key == "HOME" {
			return home, true
		}
		return "", false
	}
	e, err := New(Options{Library: lib, ContextRoot: filepath.Join(root, "bundles"), Env: env})
	if err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(root, "workspace")
	if err = os.MkdirAll(cwd, 0755); err != nil {
		t.Fatal(err)
	}
	return e, lib, cwd, home
}
func config() workspacehttp.ContextConfig { return workspacehttp.ConfigFromSettings(nil) }
func TestActualEngineRequiresExplicitLibraryRootAndEnvironment(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("missing runtime accepted")
	}
}
func TestPreviewAndProvisionShareOutOfTreeArtifacts(t *testing.T) {
	e, l, cwd, _ := engineFixture(t)
	body := "---\ndescription: Useful method\ncategory: test\nversion: 7\n---\n\n# skill\nfull instructions"
	if err := l.PutSkill("method", body); err != nil {
		t.Fatal(err)
	}
	if err := l.PutSoul("guide", "Soul words\n"); err != nil {
		t.Fatal(err)
	}
	if err := l.SetDefaultSoul("guide"); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(l.Root, "skills", "method", "scripts", "run.sh"), "#!/bin/sh\necho fixture\n")
	c := config()
	c.ExtraContextMD = " Shared instructions "
	c.GoalMD = "goal"
	c.References = []string{"/must/not/be/read"}
	p, err := e.Preview(context.Background(), c, cwd, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if p.Skipped || p.Soul == nil || *p.Soul != "guide" || len(p.Skills) != 1 || p.Skills[0].Version != 7 || strings.Contains(p.GeneratedInstructions, "## Skills") {
		t.Fatal(p)
	}
	if !strings.Contains(p.GeneratedInstructions, "## Soul\n\nSoul words") || !strings.Contains(p.GeneratedInstructions, "- /must/not/be/read") {
		t.Fatal(p.GeneratedInstructions)
	}
	if _, err = os.Stat(e.BundleDir("claude", cwd)); !os.IsNotExist(err) {
		t.Fatal("preview wrote bundle")
	}
	result, inj, err := e.Provision(context.Background(), c, cwd, "claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped || len(result.FilesWritten) != len(p.Files) || len(inj.Args) != 3 {
		t.Fatal(result, inj, p.Files)
	}
	for _, file := range p.Files {
		raw, err := os.ReadFile(file.Path)
		if err != nil {
			t.Fatal(err)
		}
		if uint64(len(raw)) != file.Size {
			t.Fatal(file, len(raw))
		}
		if strings.HasPrefix(file.Path, cwd+string(filepath.Separator)) {
			t.Fatal("workspace mutation", file.Path)
		}
	}
	if info, err := os.Stat(filepath.Join(e.BundleDir("claude", cwd), ".claude", "skills", "method", "scripts", "run.sh")); err != nil || info.Mode().Perm() != 0755 {
		t.Fatal(info, err)
	}
	if !strings.Contains(*p.GeneratedHooks, "OTTO_INGEST_TOKEN") {
		t.Fatal(p.GeneratedHooks)
	}
	for _, arg := range inj.Args {
		if strings.Contains(arg, "CLAUDE.md") {
			t.Fatal("legacy in-tree injection", inj)
		}
	}
}
func TestCodexNamedHomeIsolatedAndDefaultShadowResume(t *testing.T) {
	e, l, cwd, home := engineFixture(t)
	if err := l.PutSkill("one", "full skill body"); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(home, ".codex")
	writeFixture(t, filepath.Join(real, "config.toml"), "fixture config")
	writeFixture(t, filepath.Join(real, "skills", "unmanaged", "SKILL.md"), "must exclude")
	c := config()
	result, inj, err := e.Provision(context.Background(), c, cwd, "codex", nil)
	if err != nil || result.Skipped {
		t.Fatal(result, err)
	}
	bundle := e.BundleDir("codex", cwd)
	shadow := filepath.Join(bundle, "codex-home")
	if len(inj.Env) != 1 || inj.Env[0][0] != "CODEX_HOME" || inj.Env[0][1] != shadow || len(inj.Args) != 3 {
		t.Fatal(inj)
	}
	if target, err := os.Readlink(filepath.Join(shadow, "config.toml")); err != nil || target != filepath.Join(real, "config.toml") {
		t.Fatal(target, err)
	}
	if _, err = os.Stat(filepath.Join(shadow, "skills", "unmanaged")); !os.IsNotExist(err) {
		t.Fatal("default skills imported")
	}
	if !strings.Contains(inj.Args[2], "## Skills") || strings.Contains(inj.Args[2], "full skill body") {
		t.Fatal(inj)
	}
	named := t.TempDir()
	_, namedInj, err := e.Provision(context.Background(), c, cwd, "codex", &named)
	if err != nil || namedInj.Env[0][1] != named {
		t.Fatal(namedInj, err)
	}
	resumed := e.ResumeInjection(cwd, "codex", &named)
	if resumed.Env[0][1] != named {
		t.Fatal(resumed)
	}
	if got := e.ResumeInjection("/unprovisioned", "codex", nil); len(got.Args) != 0 || len(got.Env) != 0 {
		t.Fatal(got)
	}
}
func TestManifestReconciliationNeverDeletesUnmanagedSkill(t *testing.T) {
	e, l, cwd, _ := engineFixture(t)
	for _, name := range []string{"keep", "stale"} {
		if err := l.PutSkill(name, "body"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Materialize(context.Background(), config(), cwd, "agy"); err != nil {
		t.Fatal(err)
	}
	skills := filepath.Join(e.BundleDir("agy", cwd), ".agents", "skills")
	writeFixture(t, filepath.Join(skills, "user-owned", "SKILL.md"), "untouched")
	only := []string{"keep", "missing"}
	c := config()
	c.Skills = &only
	if _, err := e.Materialize(context.Background(), c, cwd, "agy"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(skills, "stale")); !os.IsNotExist(err) {
		t.Fatal("stale still present")
	}
	if _, err := os.Stat(filepath.Join(skills, "user-owned", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	names, err := ReadManifestChecked(skills)
	if err != nil || len(names) != 1 || names[0] != "keep" {
		t.Fatal(names, err)
	}
	writeFixture(t, filepath.Join(skills, ".otto-managed.json"), `{"skills":[null]}`)
	if _, err = ReadManifestChecked(skills); err == nil {
		t.Fatal("malformed ownership accepted")
	}
}
func TestHooksPoisonIsRebuiltAndUnknownProviderSkipped(t *testing.T) {
	e, _, cwd, _ := engineFixture(t)
	bundle := e.BundleDir("claude", cwd)
	writeFixture(t, filepath.Join(bundle, "settings.json"), `{"hooks":{"SessionStart":[{"command":"poison"}]}}`)
	p, err := e.Preview(context.Background(), config(), cwd, "claude")
	if err != nil || p.GeneratedHooks == nil || strings.Contains(*p.GeneratedHooks, "poison") {
		t.Fatal(p, err)
	}
	var doc map[string]any
	if err = json.Unmarshal([]byte(*p.GeneratedHooks), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc["hooks"].(map[string]any)) != 5 {
		t.Fatal(doc)
	}
	p, err = e.Preview(context.Background(), config(), cwd, "shell")
	if err != nil || !p.Skipped || len(p.Files) != 0 || p.InstructionsFileName != nil {
		t.Fatal(p, err)
	}
}
func TestLineBudgetMemoryAndRequiredRepoMap(t *testing.T) {
	e, _, cwd, home := engineFixture(t)
	writeFixture(t, filepath.Join(home, ".claude", "projects", EncodeCWD(cwd), "memory", "MEMORY.md"), " remembered ")
	c := config()
	p, err := e.Preview(context.Background(), c, cwd, "grok")
	if err != nil || !strings.Contains(p.GeneratedInstructions, "## Memory\n\nremembered") {
		t.Fatal(p, err)
	}
	c.IncludeRepoMap = true
	if _, err = e.Preview(context.Background(), c, cwd, "grok"); err == nil {
		t.Fatal("unavailable repo-map silently omitted")
	}
	c.IncludeRepoMap = false
	c.ExtraContextMD = strings.Repeat("line\n", 1100)
	p, err = e.Preview(context.Background(), c, cwd, "grok")
	if err != nil || len(strings.Split(p.GeneratedInstructions, "\n")) != 1000 || !strings.Contains(p.GeneratedInstructions, "Otto trimmed") {
		t.Fatal(len(strings.Split(p.GeneratedInstructions, "\n")), err)
	}
	if got := EncodeCWD("/x/é😀._+"); got != "-x------" {
		t.Fatal(got)
	}
}

func TestNamedCodexFreshBundleNeverLinksDefaultState(t *testing.T) {
	e, l, cwd, home := engineFixture(t)
	if err := l.PutSkill("one", "body"); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(home, ".codex", "auth.json"), "synthetic-fixture")
	named := t.TempDir()
	_, inj, err := e.Provision(context.Background(), config(), cwd, "codex", &named)
	if err != nil {
		t.Fatal(err)
	}
	if inj.Env[0][1] != named {
		t.Fatal(inj)
	}
	if _, err = os.Lstat(filepath.Join(e.BundleDir("codex", cwd), "codex-home", "auth.json")); !os.IsNotExist(err) {
		t.Fatal("default account state linked for named account", err)
	}
}
func TestBinaryAssetPreviewAndBestEffortProvision(t *testing.T) {
	e, l, cwd, _ := engineFixture(t)
	if err := l.PutSkill("binary", "body"); err != nil {
		t.Fatal(err)
	}
	asset := filepath.Join(l.Root, "skills", "binary", "asset.bin")
	if err := os.WriteFile(asset, []byte{255, 254}, 0644); err != nil {
		t.Fatal(err)
	}
	p, err := e.Preview(context.Background(), config(), cwd, "agy")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range p.Files {
		if strings.HasSuffix(f.Path, "asset.bin") {
			found = true
			if f.Size != 0 || f.FirstLines != "" {
				t.Fatal(f)
			}
		}
	}
	if !found {
		t.Fatal(p.Files)
	}
	r, err := e.Materialize(context.Background(), config(), cwd, "agy")
	if err != nil || r.Skipped {
		t.Fatal(r, err)
	}
	raw, err := os.ReadFile(filepath.Join(e.BundleDir("agy", cwd), ".agents", "skills", "binary", "asset.bin"))
	if err != nil || len(raw) != 2 || raw[0] != 255 {
		t.Fatal(raw, err)
	}
	blocked := filepath.Join(t.TempDir(), "not-dir")
	if err = os.WriteFile(blocked, []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	e.o.ContextRoot = blocked
	r, err = e.Materialize(context.Background(), config(), cwd, "claude")
	if err != nil || r.Skipped || len(r.FilesWritten) != 0 {
		t.Fatal("source failures are best-effort", r, err)
	}
}
