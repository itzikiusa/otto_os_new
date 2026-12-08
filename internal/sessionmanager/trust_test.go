package sessionmanager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestScopedClaudeTrustPreservesStatePermissionsAndDoesNotRewriteExistingGrant(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	path := filepath.Join(home, ".claude.json")
	original := `{"oauthAccount":{"preserve":true},"projects":{"/other":{"cost":1}}}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	trust := NewTrustStore(home)
	if err := trust.Ensure("claude", cwd); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err = json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	projects := root["projects"].(map[string]any)
	if root["oauthAccount"].(map[string]any)["preserve"] != true || projects["/other"].(map[string]any)["cost"] != float64(1) || projects[cwd].(map[string]any)["hasTrustDialogAccepted"] != true {
		t.Fatalf("merged trust=%s", raw)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Fatalf("permissions=%v", info.Mode())
	}
	// Native Claude drops onboarding on save. That key is not a missing grant.
	projects[cwd].(map[string]any)["hasCompletedProjectOnboarding"] = nil
	raw, _ = json.Marshal(root)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	fixed := time.Unix(1600000000, 0)
	if err = os.Chtimes(path, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	if err = trust.Ensure("claude", cwd); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !after.ModTime().Equal(fixed) {
		t.Fatal("already trusted file was rewritten")
	}
	corrupt := []byte(`{"projects":`)
	if err = os.WriteFile(path, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if err = trust.Ensure("claude", cwd); err == nil {
		t.Fatal("malformed native config was accepted")
	}
	afterRaw, _ := os.ReadFile(path)
	if string(afterRaw) != string(corrupt) {
		t.Fatal("malformed native config was overwritten")
	}
}

func TestConcurrentScopedTrustMergesAllProjectsAndCodexRetainsExistingUntrustedHeader(t *testing.T) {
	home := t.TempDir()
	trust := NewTrustStore(home)
	dirs := []string{t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()}
	var wg sync.WaitGroup
	errs := make(chan error, len(dirs))
	for _, cwd := range dirs {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- trust.Ensure("claude", cwd) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
	var root struct{ Projects map[string]any }
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range dirs {
		if root.Projects[cwd] == nil {
			t.Fatalf("lost concurrent project %s", cwd)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	codex := filepath.Join(home, ".codex", "config.toml")
	current := "model = \"keep\"\n[projects.\"/workspace\"]\ntrust_level = \"untrusted\"\n"
	if err := os.WriteFile(codex, []byte(current), 0600); err != nil {
		t.Fatal(err)
	}
	if err := trust.Ensure("codex", "/workspace"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(codex)
	if string(after) != current {
		t.Fatalf("source existing-header behavior changed: %q", after)
	}
	if err := trust.Ensure("codex", "/new"); err != nil {
		t.Fatal(err)
	}
	after, _ = os.ReadFile(codex)
	if !strings.HasSuffix(string(after), "\n[projects.\"/new\"]\ntrust_level = \"trusted\"\n") {
		t.Fatalf("codex trust=%q", after)
	}
}

func TestGrokTrustRepairsTimestampAndSkipsBroadHomeRoot(t *testing.T) {
	home := t.TempDir()
	trust := NewTrustStore(home)
	path := filepath.Join(home, ".grok", "trusted_folders.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[folders.\"/existing\"]\ntrusted = true\ndecided_at = \"2020-01-01T00:00:00Z\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := trust.Ensure("grok", home); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "[folders.\""+home+"\"]") || !strings.Contains(string(raw), "decided_at = 1577836800\n") {
		t.Fatalf("grok repair=%q", raw)
	}
	if err := trust.Ensure("unknown", t.TempDir()); err != nil {
		t.Fatal(err)
	}
}
