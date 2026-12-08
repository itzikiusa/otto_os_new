package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowsAutomaticallyInstallsThreads(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	writePluginRelease(t, data, "threads", "v1.0.0", true)
	writePluginRelease(t, data, "workflows", "v1.1.0-rc.2", false)
	usePluginReleaseFixture(t, data)
	if err := run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "--channel", "rc", "workflows"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	assertThreadVersion(t, root, "v1.0.0")
	assertFile(t, filepath.Join(root, "workflows", "active.json"), "v1.1.0-rc.2")
}

func TestPersonalAgentsPreservesThreadsChannel(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	writePluginRelease(t, data, "threads", "v1.2.0-rc.3", true)
	writePluginRelease(t, data, "personal-agents", "v1.0.0", false)
	usePluginReleaseFixture(t, data)
	if err := run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "--channel", "rc", "threads"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "personal-agents"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	assertThreadVersion(t, root, "v1.2.0-rc.3")
	assertFile(t, filepath.Join(root, "personal-agents", "active.json"), "v1.0.0")
}

func TestIncompatibleThreadsPreventsDependentActivation(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	writePluginRelease(t, data, "threads", "v1.0.0", false)
	writePluginRelease(t, data, "workflows", "v1.0.0", false)
	usePluginReleaseFixture(t, data)
	err := run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "workflows"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "does not export runtimeThreadView") {
		t.Fatalf("got %v, want incompatible Threads error", err)
	}
	for _, slug := range []string{"threads", "workflows"} {
		if _, err := os.Stat(filepath.Join(root, slug, "active.json")); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s selection: %v", slug, err)
		}
	}
}

func writePluginRelease(t *testing.T, dir, slug, version string, threadExports bool) {
	t.Helper()
	binary, archiveName := assetNames(slug)
	files := fixturePackageFiles(t, version, binary, 1)
	oldUI := files[uiManifest]
	files[uiManifest] = strings.Replace(oldUI, `"plugin":"git"`, `"plugin":"`+slug+`"`, 1)
	if threadExports {
		files[uiManifest] = strings.Replace(files[uiManifest], `"embeds":{}`, `"embeds":{`+
			`"runtimeThreadView":{"file":"chunks/page.mjs","export":"default"},`+
			`"runtimeMentionMenu":{"file":"chunks/page.mjs","export":"default"},`+
			`"ideRuntimeBridge":{"file":"chunks/page.mjs","export":"ideRuntimeBridge"}}`, 1)
	}
	manifest := strings.Replace(files[packageManifest], fixtureDigest(oldUI), fixtureDigest(files[uiManifest]), 1)
	files[packageManifest] = strings.Replace(manifest, `"plugin":"git"`, `"plugin":"`+slug+`"`, 1)
	archive := makeArchive(t, files, nil)
	metadata := releasePage(version, asset(archiveName, archive))
	if strings.Contains(version, "-rc.") {
		metadata = strings.Replace(metadata, `"published_at"`, `"prerelease":true,"published_at"`, 1)
	}
	for name, contents := range map[string]string{slug + ".json": metadata, archiveName: archive} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func usePluginReleaseFixture(t *testing.T, dir string) {
	t.Helper()
	bin := t.TempDir()
	script := `#!/bin/sh
set -eu
case "$1" in
  api) prefix=${6#repos/itzikiusa/otto-plugin-}; slug=${prefix%%/*}; exec /bin/cat "$PLUGIN_FIXTURE/$slug.json" ;;
  release) exec /bin/cat "$PLUGIN_FIXTURE/$7" ;;
  *) exit 64 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PLUGIN_FIXTURE", dir)
}

func assertThreadVersion(t *testing.T, root, version string) {
	t.Helper()
	selected, err := selectedThreads(root, nil)
	if err != nil || !selected {
		t.Fatalf("Threads selected=%v err=%v", selected, err)
	}
	assertFile(t, filepath.Join(root, "threads", "active.json"), version)
}

func assertFile(t *testing.T, path, expected string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), expected) {
		t.Fatalf("%s = %q, err %v, expected %q", path, data, err, expected)
	}
}
