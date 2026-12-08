package sessionmcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func launchers(t *testing.T) *Launchers {
	t.Helper()
	return NewLaunchers(LauncherOptions{TempDir: t.TempDir(), LookupEnv: func(k string) (string, bool) {
		if k == "OTTO_BROWSER_MCP" {
			return "fixture-browser --local", true
		}
		return "", false
	}, Executable: func() (string, error) { return "/fixture/ottod", nil }})
}
func readConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	if e = json.Unmarshal(b, &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func server(name string) ServerSpec {
	return ServerSpec{Name: name, Command: "node", Args: []string{"fixture.js"}, Env: map[string]string{}}
}
func tools() ToolsServer {
	return ToolsServer{Command: "/fixture/ottod", Args: []string{"mcp-tools"}, Env: map[string]string{"OTTO_MCP_TOKEN": "SYNTHETIC-SESSION-TOKEN"}}
}
func TestJSONManagedSetDisableAndUntrackedEntries(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	path := filepath.Join(cwd, ".mcp.json")
	if e := os.WriteFile(path, []byte(`{"theme":"kept","mcpServers":{"hand":{"command":"mine"}}}`), 0600); e != nil {
		t.Fatal(e)
	}
	names, e := l.Reconcile(context.Background(), cwd, ManagedConfig{Browser: true, UserServers: ptr([]ServerSpec{server("jira")}), OttoTools: ptr(tools())})
	if e != nil || !reflect.DeepEqual(names, []string{"otto-browser", "otto", "jira"}) {
		t.Fatal(names, e)
	}
	doc := readConfig(t, path)
	entries := doc["mcpServers"].(map[string]any)
	if len(entries) != 4 || doc["theme"] != "kept" || entries["otto"].(map[string]any)["env"] != nil {
		t.Fatal(doc)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "SYNTHETIC-SESSION-TOKEN") {
		t.Fatal("per-session credential leaked into shared launcher")
	}
	names, e = l.Reconcile(context.Background(), cwd, DefaultConfig())
	if e != nil || len(names) != 0 {
		t.Fatal(names, e)
	}
	doc = readConfig(t, path)
	if len(doc["mcpServers"].(map[string]any)) != 1 || doc["ottoManagedServers"] != nil {
		t.Fatal(doc)
	}
}
func TestUnknownServerLookupPreservesManagedUsersButReconcilesReserved(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	_, e := l.Reconcile(context.Background(), cwd, ManagedConfig{Browser: true, UserServers: ptr([]ServerSpec{server("jira")})})
	if e != nil {
		t.Fatal(e)
	}
	names, e := l.Reconcile(context.Background(), cwd, ManagedConfig{UserServers: nil})
	if e != nil || !reflect.DeepEqual(names, []string{"jira"}) {
		t.Fatal(names, e)
	}
	doc := readConfig(t, filepath.Join(cwd, ".mcp.json"))
	servers := doc["mcpServers"].(map[string]any)
	if servers["jira"] == nil || servers["otto-browser"] != nil {
		t.Fatal(doc)
	}
}
func TestMissingMarkerAdoptsOnlyReservedAndCurrentlyEnabledNames(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	path := filepath.Join(cwd, ".mcp.json")
	os.WriteFile(path, []byte(`{"mcpServers":{"otto":{"command":"old"},"otto-browser":{"command":"old"},"jira":{"command":"old"},"stale-unmarked":{"command":"hand"}}}`), 0600)
	_, e := l.Reconcile(context.Background(), cwd, ManagedConfig{UserServers: ptr([]ServerSpec{server("jira"), server("otto"), server("otto-browser")})})
	if e != nil {
		t.Fatal(e)
	}
	d := readConfig(t, path)
	s := d["mcpServers"].(map[string]any)
	if len(s) != 2 || s["stale-unmarked"] == nil || s["otto"] != nil || s["otto-browser"] != nil {
		t.Fatal(d)
	}
}
func TestLauncherConcurrentReconciliationIsAtomic(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	var workers sync.WaitGroup
	for i := 0; i < 12; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if _, e := l.Reconcile(context.Background(), cwd, ManagedConfig{Browser: true, UserServers: ptr([]ServerSpec{server("jira")}), OttoTools: ptr(tools())}); e != nil {
				t.Error(e)
			}
		}()
	}
	workers.Wait()
	d := readConfig(t, filepath.Join(cwd, ".mcp.json"))
	if len(d["mcpServers"].(map[string]any)) != 3 {
		t.Fatal(d)
	}
}
func TestUnreadableOrNonUTF8LauncherIsNeverOverwritten(t *testing.T) {
	l := launchers(t)
	for _, body := range [][]byte{[]byte("{malformed"), {0xff, 0xfe, 0}, []byte(`{"mcpServers":[]}`)} {
		cwd := t.TempDir()
		path := filepath.Join(cwd, ".mcp.json")
		os.WriteFile(path, body, 0600)
		if _, e := l.Reconcile(context.Background(), cwd, ManagedConfig{Browser: true}); e == nil {
			t.Fatal("invalid launcher replaced")
		}
		got, _ := os.ReadFile(path)
		if !reflect.DeepEqual(got, body) {
			t.Fatal("user file overwritten")
		}
	}
}
func TestAGYHasOwnLauncherAndSecretEnvIsOutsideCWD(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	s := server("jira")
	s.Env = map[string]string{"TOKEN": "SYNTHETIC-USER-SECRET", "QUOTED": "a'b\nline"}
	names, e := l.ReconcileAGY(context.Background(), cwd, ManagedConfig{UserServers: ptr([]ServerSpec{s}), OttoTools: ptr(tools())})
	if e != nil || !reflect.DeepEqual(names, []string{"otto", "jira"}) {
		t.Fatal(names, e)
	}
	path := filepath.Join(cwd, ".agents", "mcp_config.json")
	d := readConfig(t, path)
	entry := d["mcpServers"].(map[string]any)["jira"].(map[string]any)
	args := entry["args"].([]any)
	envPath := args[2].(string)
	if strings.HasPrefix(envPath, cwd+string(os.PathSeparator)) {
		t.Fatal("secret file under worktree")
	}
	info, e := os.Stat(envPath)
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, e)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "SYNTHETIC-USER-SECRET") {
		t.Fatal("secret in launcher")
	}
	out, e := exec.Command("/bin/sh", "-c", EnvExecScript, envPath, "/bin/sh", "-c", `printf '%s|%s' "$TOKEN" "$QUOTED"`).Output()
	if e != nil || string(out) != "SYNTHETIC-USER-SECRET|a'b\nline" {
		t.Fatal("private shell env failed", e)
	}
	if _, e = l.ReconcileAGY(context.Background(), cwd, DefaultConfig()); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(envPath); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("disabled server env lingered", e)
	}
}
func TestCodexExactOverridesAndNoCredentialsOnArgv(t *testing.T) {
	args := CodexMCPInjectArgs(`/p"q\\bin`, `/tmp/creds.json`)
	if !reflect.DeepEqual(args, []string{"-c", `mcp_servers.otto.command="/p\"q\\\\bin"`, "-c", `mcp_servers.otto.args=["mcp-tools","--config","/tmp/creds.json"]`, "-c", `mcp_servers.otto.tool_timeout_sec=960`}) {
		t.Fatal(args)
	}
	l := launchers(t)
	users := []ServerSpec{server("Linear MCP"), server("a.b"), server("a_b"), server("bad.env"), server("otto")}
	users[3].Env = map[string]string{"BAD-KEY": "SYNTHETIC-SECRET"}
	out := l.CodexUserServerArgs(users, func(s ServerSpec) (string, error) { return "/private/fixture.env", nil })
	if !reflect.DeepEqual(out.Delivered, []string{"Linear MCP", "a_b"}) {
		t.Fatal(out)
	}
	if strings.Contains(strings.Join(out.Args, " "), "SYNTHETIC-SECRET") {
		t.Fatal("env on argv")
	}
	s := server("jira")
	s.Env = map[string]string{"TOKEN": "SYNTHETIC-SECRET"}
	out = l.CodexUserServerArgs([]ServerSpec{s}, func(ServerSpec) (string, error) { return "/private/fixture.env", nil })
	if len(out.Args) != 6 || !strings.Contains(out.Args[1], `"/bin/sh"`) || !strings.Contains(out.Args[3], "/private/fixture.env") {
		t.Fatal(out)
	}
}
func TestBrowserDiscoverySourceOrderAndPinnedFallback(t *testing.T) {
	bin := t.TempDir()
	if e := os.WriteFile(filepath.Join(bin, "loom-mcp-browser"), []byte("fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	l := NewLaunchers(LauncherOptions{TempDir: t.TempDir(), LookupEnv: func(k string) (string, bool) {
		if k == "OTTO_BROWSER_MCP" {
			return `custom 'two words'`, true
		}
		if k == "PATH" {
			return bin, true
		}
		return "", false
	}, Executable: func() (string, error) { return filepath.Join(bin, "ottod"), nil }})
	p, args := l.BrowserCommand()
	if p != "custom" || !reflect.DeepEqual(args, []string{"two words"}) {
		t.Fatal(p, args)
	}
	l = NewLaunchers(LauncherOptions{TempDir: t.TempDir(), LookupEnv: func(string) (string, bool) { return "", false }, Executable: func() (string, error) { return filepath.Join(bin, "ottod"), nil }})
	p, args = l.BrowserCommand()
	if p != filepath.Join(bin, "loom-mcp-browser") || len(args) != 0 {
		t.Fatal(p, args)
	}
	l = NewLaunchers(LauncherOptions{TempDir: t.TempDir(), LookupEnv: func(string) (string, bool) { return "", false }, Executable: func() (string, error) { return "/missing/ottod", nil }})
	p, args = l.BrowserCommand()
	if p != "npx" || !reflect.DeepEqual(args, []string{"-y", "@playwright/mcp@0.0.82"}) {
		t.Fatal(p, args)
	}
}

func TestUnsetPATHDoesNotSearchCurrentDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	os.WriteFile(filepath.Join(dir, "loom-mcp-browser"), []byte("private fixture"), 0600)
	l := NewLaunchers(LauncherOptions{TempDir: t.TempDir(), LookupEnv: func(string) (string, bool) { return "", false }, Executable: func() (string, error) { return "/missing/ottod", nil }})
	p, _ := l.BrowserCommand()
	if p != "npx" {
		t.Fatal("source only searches PATH when environment variable exists", p)
	}
}

func TestAllLauncherFormatsKeepResolvedSecretsOutsideCWD(t *testing.T) {
	l := launchers(t)
	cwd := t.TempDir()
	s := server("jira")
	s.Env = map[string]string{"TOKEN": "SYNTHETIC-NEVER-IN-WORKTREE"}
	cfg := ManagedConfig{UserServers: ptr([]ServerSpec{s}), OttoTools: ptr(tools())}
	if _, e := l.Reconcile(context.Background(), cwd, cfg); e != nil {
		t.Fatal(e)
	}
	if _, e := l.ReconcileAGY(context.Background(), cwd, cfg); e != nil {
		t.Fatal(e)
	}
	if e := l.EnableOttoToolsGrok(context.Background(), cwd, tools()); e != nil {
		t.Fatal(e)
	}
	if e := l.ReconcileUserServersGrok(context.Background(), cwd, []ServerSpec{s}); e != nil {
		t.Fatal(e)
	}
	if e := filepath.WalkDir(cwd, func(path string, entry os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !entry.IsDir() {
			raw, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			if strings.Contains(string(raw), "SYNTHETIC-NEVER-IN-WORKTREE") || strings.Contains(string(raw), "SYNTHETIC-SESSION-TOKEN") {
				t.Errorf("credential persisted under worktree: %s", path)
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
}
