package sessionmcp

import (
	"context"
	"github.com/pelletier/go-toml/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func grokDoc(t *testing.T, path string) map[string]any {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	if e = toml.Unmarshal(b, &m); e != nil {
		t.Fatal(e, string(b))
	}
	return m
}
func TestGrokLosslessManagedTablesAndTOML11(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	path := filepath.Join(cwd, ".grok", "config.toml")
	os.MkdirAll(filepath.Dir(path), 0700)
	body := "# human preference\nmodel = 'kept' # human inline\nfeatures = {\n  color = true,\n}\n\n[mcp_servers.hand]\ncommand = 'mine' # untouched\n"
	os.WriteFile(path, []byte(body), 0600)
	if e := l.EnableOttoToolsGrok(context.Background(), cwd, tools()); e != nil {
		t.Fatal(e)
	}
	if e := l.ReconcileUserServersGrok(context.Background(), cwd, []ServerSpec{server("jira"), server("Linear MCP")}); e != nil {
		t.Fatal(e)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "# human preference\nmodel = 'kept' # human inline") || !strings.Contains(string(raw), "command = 'mine' # untouched") {
		t.Fatal("unrelated formatting destroyed", string(raw))
	}
	d := grokDoc(t, path)
	m := d["mcp_servers"].(map[string]any)
	if len(m) != 4 || m["otto"].(map[string]any)["env"] != nil {
		t.Fatal(d)
	}
	if e := l.ReconcileUserServersGrok(context.Background(), cwd, nil); e != nil {
		t.Fatal(e)
	}
	d = grokDoc(t, path)
	m = d["mcp_servers"].(map[string]any)
	if len(m) != 2 || m["otto"] == nil || m["hand"] == nil || d["otto_managed_servers"] != nil {
		t.Fatal(d)
	}
}
func TestGrokUnmarkedEntriesAndFailedEnvMarkerSourceQuirk(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	path := filepath.Join(cwd, ".grok", "config.toml")
	os.MkdirAll(filepath.Dir(path), 0700)
	os.WriteFile(path, []byte("[mcp_servers.hand]\ncommand='mine'\n"), 0600)
	bad := server("bad")
	bad.Env = map[string]string{"BAD-KEY": "synthetic"}
	if e := l.ReconcileUserServersGrok(context.Background(), cwd, []ServerSpec{bad}); e != nil {
		t.Fatal(e)
	}
	d := grokDoc(t, path)
	m := d["mcp_servers"].(map[string]any)
	if m["hand"] == nil || m["bad"] != nil || !reflect.DeepEqual(d["otto_managed_servers"], []any{"bad"}) {
		t.Fatal(d)
	}
}
func TestRetirePreviewsAndChecksEveryLauncherBeforeWriting(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	cfg := ManagedConfig{UserServers: ptr([]ServerSpec{server("jira"), server("other")})}
	l.Reconcile(context.Background(), cwd, cfg)
	l.ReconcileAGY(context.Background(), cwd, cfg)
	l.ReconcileUserServersGrok(context.Background(), cwd, *cfg.UserServers)
	jsonPath := filepath.Join(cwd, ".mcp.json")
	before, _ := os.ReadFile(jsonPath)
	if e := l.RetireUserServer(context.Background(), cwd, "jira", false); e != nil {
		t.Fatal(e)
	}
	after, _ := os.ReadFile(jsonPath)
	if string(before) != string(after) {
		t.Fatal("preview wrote")
	}
	grokPath := filepath.Join(cwd, ".grok", "config.toml")
	os.WriteFile(grokPath, []byte("[mcp_servers.jira]\ncommand='hand'\n"), 0600)
	if e := l.RetireUserServer(context.Background(), cwd, "jira", true); e == nil || !strings.Contains(e.Error(), "untracked direct MCP entry 'jira'") {
		t.Fatal(e)
	}
	after, _ = os.ReadFile(jsonPath)
	if string(before) != string(after) {
		t.Fatal("retirement partially committed before refusal")
	}
	if e := l.ReconcileUserServersGrok(context.Background(), cwd, *cfg.UserServers); e != nil {
		t.Fatal(e)
	}
	if e := l.RetireUserServer(context.Background(), cwd, "jira", true); e != nil {
		t.Fatal(e)
	}
	d := readConfig(t, jsonPath)
	if d["mcpServers"].(map[string]any)["jira"] != nil || d["mcpServers"].(map[string]any)["other"] == nil {
		t.Fatal(d)
	}
	if grokDoc(t, grokPath)["mcp_servers"].(map[string]any)["jira"] != nil {
		t.Fatal("grok not retired")
	}
}
func TestLauncherGitExcludesNestedAndLinkedWorktree(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "linked"}[linked], func(t *testing.T) {
			l := launchers(t)
			top := t.TempDir()
			common := filepath.Join(top, ".git")
			if linked {
				common = t.TempDir()
				gitdir := filepath.Join(common, "worktrees", "fixture")
				os.MkdirAll(gitdir, 0700)
				os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0600)
				os.WriteFile(filepath.Join(top, ".git"), []byte("gitdir: "+gitdir+"\n"), 0600)
			} else {
				os.MkdirAll(common, 0700)
			}
			cwd := filepath.Join(top, "nested")
			os.MkdirAll(cwd, 0700)
			for i := 0; i < 2; i++ {
				if _, e := l.Reconcile(context.Background(), cwd, ManagedConfig{Browser: true}); e != nil {
					t.Fatal(e)
				}
			}
			b, e := os.ReadFile(filepath.Join(common, "info", "exclude"))
			if e != nil {
				t.Fatal(e)
			}
			for _, p := range []string{"/nested/.mcp.json", "/nested/.agents/mcp_config.json", "/nested/.grok/config.toml"} {
				if strings.Count(string(b), p) != 1 {
					t.Fatal(string(b))
				}
			}
		})
	}
}
func TestSweepLauncherEnvFilesUsesExactNameSuffix(t *testing.T) {
	l := launchers(t)
	s := server("a/b")
	s.Env = map[string]string{"TOKEN": "synthetic"}
	for i := 0; i < 2; i++ {
		if _, e := l.Reconcile(context.Background(), t.TempDir(), ManagedConfig{UserServers: ptr([]ServerSpec{s})}); e != nil {
			t.Fatal(e)
		}
	}
	other := server("a_b")
	other.Env = s.Env
	l.Reconcile(context.Background(), t.TempDir(), ManagedConfig{UserServers: ptr([]ServerSpec{other})})
	if n := l.SweepLauncherEnvFiles(context.Background(), "a/b"); n != 2 {
		t.Fatal(n)
	}
	entries, _ := os.ReadDir(filepath.Join(l.temp, "otto-mcp"))
	if len(entries) != 1 {
		t.Fatal(entries)
	}
}

func TestRetirePreservesNonStringMarkerItems(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	path := filepath.Join(cwd, ".mcp.json")
	os.WriteFile(path, []byte(`{"mcpServers":{"jira":{"command":"mine"}},"ottoManagedServers":["jira",{"hand":"marker"},[1],7]}`), 0600)
	gpath := filepath.Join(cwd, ".grok", "config.toml")
	os.MkdirAll(filepath.Dir(gpath), 0700)
	os.WriteFile(gpath, []byte("otto_managed_servers = ['jira', 7]\n[mcp_servers.jira]\ncommand='fixture'\n"), 0600)
	if e := l.RetireUserServer(context.Background(), cwd, "jira", true); e != nil {
		t.Fatal(e)
	}
	d := readConfig(t, path)
	if len(d["ottoManagedServers"].([]any)) != 3 {
		t.Fatal(d)
	}
	g := grokDoc(t, gpath)
	if !reflect.DeepEqual(g["otto_managed_servers"], []any{int64(7)}) {
		t.Fatal(g)
	}
}
func TestNoOpDoesNotCreateLaunchersAndUnknownEnvIsPreserved(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	if _, e := l.Reconcile(context.Background(), cwd, DefaultConfig()); e != nil {
		t.Fatal(e)
	}
	if e := l.ReconcileUserServersGrok(context.Background(), cwd, nil); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{filepath.Join(cwd, ".mcp.json"), filepath.Join(cwd, ".grok", "config.toml")} {
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			t.Fatal("empty config created", p, e)
		}
	}
	s := server("jira")
	s.Env = map[string]string{"TOKEN": "synthetic"}
	l.Reconcile(context.Background(), cwd, ManagedConfig{UserServers: ptr([]ServerSpec{s})})
	path := l.launcherEnvPath(cwd, s.Name)
	before, _ := os.ReadFile(path)
	l.Reconcile(context.Background(), cwd, ManagedConfig{UserServers: nil})
	after, e := os.ReadFile(path)
	if e != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("lookup failure removed env", e)
	}
	s.Env = nil
	l.Reconcile(context.Background(), cwd, ManagedConfig{UserServers: ptr([]ServerSpec{s})})
	if _, e = os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("removed environment lingered", e)
	}
}

func TestRetireIgnoresGrokInlineParentLikeSourceAsTable(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	path := filepath.Join(cwd, ".grok", "config.toml")
	os.MkdirAll(filepath.Dir(path), 0700)
	body := []byte("mcp_servers = { jira = { command = 'hand' } }\n")
	os.WriteFile(path, body, 0600)
	if e := l.RetireUserServer(context.Background(), cwd, "jira", true); e != nil {
		t.Fatal("source as_table ignores inline parent", e)
	}
	after, _ := os.ReadFile(path)
	if !reflect.DeepEqual(after, body) {
		t.Fatal("inline table rewritten")
	}
}
func TestGitExcludeInvalidUTF8Preserved(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	dir := filepath.Join(cwd, ".git", "info")
	os.MkdirAll(dir, 0700)
	path := filepath.Join(dir, "exclude")
	body := []byte{0xff, '\n'}
	os.WriteFile(path, body, 0600)
	if _, e := l.Reconcile(context.Background(), cwd, ManagedConfig{Browser: true}); e != nil {
		t.Fatal(e)
	}
	after, _ := os.ReadFile(path)
	if !reflect.DeepEqual(after, body) {
		t.Fatal("source read_to_string rejects invalid exclude without appending")
	}
}

func TestGrokReplacesNonArrayMarkerAsWholeItem(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	path := filepath.Join(cwd, ".grok", "config.toml")
	os.MkdirAll(filepath.Dir(path), 0700)
	os.WriteFile(path, []byte("# human\n[otto_managed_servers]\nstale = 'old marker shape'\n[native]\nkeep = 'yes'\n"), 0600)
	if e := l.ReconcileUserServersGrok(context.Background(), cwd, []ServerSpec{server("jira")}); e != nil {
		t.Fatal(e)
	}
	d := grokDoc(t, path)
	if d["stale"] != nil || !reflect.DeepEqual(d["otto_managed_servers"], []any{"jira"}) || d["native"].(map[string]any)["keep"] != "yes" {
		t.Fatal(d)
	}
}
func TestGrokArbitraryServerNameAndMarkerInlineValue(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	s := server("a.\"\n💡")
	if e := l.ReconcileUserServersGrok(context.Background(), cwd, []ServerSpec{s}); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(cwd, ".grok", "config.toml")
	d := grokDoc(t, path)
	if d["mcp_servers"].(map[string]any)[s.Name] == nil {
		t.Fatal(d)
	}
	body := "otto_managed_servers = ['jira', { hand = 'keep' }]\n[mcp_servers.jira]\ncommand='fixture'\n"
	os.WriteFile(path, []byte(body), 0600)
	if e := l.RetireUserServer(context.Background(), cwd, "jira", true); e != nil {
		t.Fatal(e)
	}
	d = grokDoc(t, path)
	marker := d["otto_managed_servers"].([]any)
	if len(marker) != 1 || marker[0].(map[string]any)["hand"] != "keep" {
		t.Fatal(d)
	}
}

func TestRetirementRefusesUntrackedAGYBeforeAnyJSONMutation(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	cfg := ManagedConfig{UserServers: ptr([]ServerSpec{server("private")})}
	if _, e := l.Reconcile(context.Background(), cwd, cfg); e != nil {
		t.Fatal(e)
	}
	agy := filepath.Join(cwd, ".agents", "mcp_config.json")
	os.MkdirAll(filepath.Dir(agy), 0700)
	os.WriteFile(agy, []byte(`{"mcpServers":{"private":{"command":"mine"}}}`), 0600)
	before, _ := os.ReadFile(filepath.Join(cwd, ".mcp.json"))
	for _, apply := range []bool{false, true} {
		e := l.RetireUserServer(context.Background(), cwd, "private", apply)
		if e == nil || !strings.Contains(e.Error(), "mcp_config.json") {
			t.Fatal(e)
		}
		after, _ := os.ReadFile(filepath.Join(cwd, ".mcp.json"))
		if !reflect.DeepEqual(before, after) {
			t.Fatal("untracked agy partially retired JSON")
		}
	}
}
