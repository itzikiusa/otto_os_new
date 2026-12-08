package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/plugins/protocol"
	"otto/internal/secrets"
)

func TestShareAndManagedCredentialsCannotAdministerPlugins(t *testing.T) {
	f := newFixture(t)
	f.installChild(t)
	if _, err := f.manager.Enable(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES('session','ws','agent','shell','Fixture','running','/tmp',?,?,?,'{"read_only":true}')`, f.root, now, now)
	if err != nil {
		t.Fatal(err)
	}
	share, _, err := f.tokens.IssueShareToken(context.Background(), f.root, "session", auth.Viewer, 3600, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/plugins", "/api/v1/plugins/fixture/echo", "/api/v1/plugin-admin"} {
		if res := f.request(t, "GET", path, share, nil); res.StatusCode != 403 {
			t.Fatal("share escaped scope", path, res.StatusCode)
		}
	}
	managed, _, err := f.tokens.IssueSessionAPIToken(context.Background(), f.root, "session")
	if err != nil {
		t.Fatal(err)
	}
	if res := f.request(t, "GET", "/api/v1/plugin-admin", managed, nil); res.StatusCode != 200 {
		t.Fatal("source permits managed root admin read", res.StatusCode)
	}
	if res := f.request(t, "POST", "/api/v1/plugin-admin/install", managed, []byte(`{"source":"unread"}`)); res.StatusCode != 403 {
		t.Fatal("managed root admin write", res.StatusCode)
	}
	if res := f.request(t, "POST", "/api/v1/plugins/fixture/echo", managed, []byte("write")); res.StatusCode != 403 {
		t.Fatal("readonly managed write", res.StatusCode)
	}
	if res := f.request(t, "GET", "/api/v1/plugins/fixture/echo", managed, nil); res.StatusCode != 201 {
		t.Fatal("readonly managed read", res.StatusCode)
	}
}

func TestProxyBoundsRequestAndTimeoutWithoutPartialSuccess(t *testing.T) {
	f := newFixture(t)
	f.installChild(t)
	if _, err := f.manager.Enable(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	res := f.request(t, "POST", "/api/v1/plugins/fixture/echo", f.rootToken, bytes.Repeat([]byte("x"), protocol.RequestBodyLimit+1))
	if res.StatusCode != 413 {
		t.Fatal("request body overflow", res.StatusCode)
	}
	f.handler.(*Handler).client = &http.Client{Timeout: 40 * time.Millisecond}
	for _, path := range []string{"/hung", "/partial"} {
		res = f.request(t, "GET", "/api/v1/plugins/fixture"+path, f.rootToken, nil)
		if res.StatusCode != 504 {
			t.Fatal("child did not produce timeout before publishing any partial success", path, res.StatusCode)
		}
	}
}

func TestPluginGrantHTTPAndAuditArePersisted(t *testing.T) {
	f := newFixture(t)
	f.installChild(t)
	path := "/api/v1/users/" + f.member + "/plugin-grants"
	res := f.request(t, "PUT", path, f.rootToken, []byte(`{"grants":[{"feature":"fixture","capability":"view"}]}`))
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode, string(read(t, res)))
	}
	res = f.request(t, "GET", path, f.rootToken, nil)
	if !bytes.Contains(read(t, res), []byte(`"capability":"view"`)) {
		t.Fatal("grant not stored")
	}
	var count int
	if err := f.store.Reader.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action='plugin_grant.changed'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("grant audit not durable", count, err)
	}
	res = f.request(t, "PUT", path, f.rootToken, []byte(`{"grants":[{"feature":"fixture","capability":"invalid"}]}`))
	if res.StatusCode != 400 {
		t.Fatal("invalid capability", res.StatusCode)
	}
	res = f.request(t, "GET", path, f.rootToken, nil)
	if !bytes.Contains(read(t, res), []byte(`"capability":"view"`)) {
		t.Fatal("failed grant write changed previous grant")
	}
}

func TestAgentChild(t *testing.T) {
	if os.Getenv("OTTO_PLUGIN_AGENT_TEST_CHILD") != "1" {
		return
	}
	body, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(3)
	}
	var req protocol.AgentRunRequest
	if json.Unmarshal(body, &req) != nil {
		os.Exit(4)
	}
	cwd, _ := os.Getwd()
	raw, _ := json.Marshal(map[string]any{"prompt": req.Prompt, "provider": req.Provider, "model": req.Model, "cwd": cwd})
	_, _ = os.Stdout.Write(raw)
	os.Exit(0)
}
func TestHostAgentUsesActualInjectedProcessAndConfiguredProvider(t *testing.T) {
	f := newFixture(t)
	p := f.installChild(t)
	if _, err := f.manager.Enable(context.Background(), p.Slug); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.Exec(`INSERT INTO settings(key,value_json) VALUES('default_provider','"codex"') ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`); err != nil {
		t.Fatal(err)
	}
	runner := AgentRunnerFunc(func(ctx context.Context, req protocol.AgentRunRequest) (string, error) {
		deadline, ok := ctx.Deadline()
		if *req.Provider == "codex" && (!ok || time.Until(deadline) > protocol.CodexRunTimeout) {
			t.Error("Codex hard deadline missing")
		}
		if *req.Provider == "claude" && ok {
			t.Error("Claude no-progress window was incorrectly imposed as a wall deadline")
		}
		binary, err := os.Executable()
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(req)
		if err != nil {
			return "", err
		}
		cmd := exec.CommandContext(ctx, binary, "-test.run=^TestAgentChild$")
		cmd.Env = append(os.Environ(), "OTTO_PLUGIN_AGENT_TEST_CHILD=1")
		cmd.Dir = *req.Cwd
		cmd.Stdin = bytes.NewReader(raw)
		out, err := cmd.Output()
		return string(out), err
	})
	f.handler.(*Handler).o.Host = NewSQLHost(f.store, secrets.NewFileStore(t.TempDir()), runner)
	cwd := t.TempDir()
	canonical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	cwd = canonical
	for _, requested := range []string{"", "claude"} {
		request := map[string]any{"prompt": "--this is free text", "cwd": cwd, "model": "fixture-model"}
		expected := "codex"
		if requested != "" {
			request["provider"] = requested
			expected = requested
		}
		body, _ := json.Marshal(request)
		res := f.request(t, "POST", "/api/v1/plugin-host/agents/run", p.Token, body)
		if res.StatusCode != 200 {
			t.Fatal(res.StatusCode, string(read(t, res)))
		}
		var reply protocol.AgentRunResponse
		if err := json.Unmarshal(read(t, res), &reply); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(reply.Text, `"provider":"`+expected+`"`) || !strings.Contains(reply.Text, "--this is free text") || !strings.Contains(reply.Text, cwd) {
			t.Fatal("host did not run real injected process", reply.Text)
		}
	}
}

func TestCapabilitiesIncludeDisabledInstalledPluginSlugs(t *testing.T) {
	f := newFixture(t)
	f.installChild(t)
	res := f.request(t, "GET", "/api/v1/auth/capabilities", f.rootToken, nil)
	if res.StatusCode != 200 {
		t.Fatal("plugin navigation capability route missing", res.StatusCode)
	}
	var body struct {
		Capabilities map[string]string `json:"capabilities"`
	}
	if err := json.Unmarshal(read(t, res), &body); err != nil {
		t.Fatal(err)
	}
	if body.Capabilities["fixture"] != "admin" || body.Capabilities["settings"] != "admin" {
		t.Fatal("root capabilities incomplete", body.Capabilities)
	}
	res = f.request(t, "GET", "/api/v1/auth/capabilities", f.memberToken, nil)
	if err := json.Unmarshal(read(t, res), &body); err != nil {
		t.Fatal(err)
	}
	if body.Capabilities["fixture"] != "none" {
		t.Fatal("ungranted plugin navigation exposed", body.Capabilities)
	}
}

func TestInstallInvalidManifestReturnsSourceBadRequest(t *testing.T) {
	f := newFixture(t)
	body, _ := json.Marshal(map[string]string{"source": t.TempDir()})
	res := f.request(t, "POST", "/api/v1/plugin-admin/install", f.rootToken, body)
	if res.StatusCode != 400 {
		t.Fatal("invalid plugin manifest must be 400", res.StatusCode, string(read(t, res)))
	}
}

func TestDefaultProviderSkipsDisabledAndUnknownCandidates(t *testing.T) {
	f := newFixture(t)
	seen := ""
	marker := errors.New("runner reached, deliberately no success reply")
	host := NewSQLHost(f.store, nil, AgentRunnerFunc(func(_ context.Context, req protocol.AgentRunRequest) (string, error) {
		seen = *req.Provider
		return "", marker
	}))
	for _, tc := range []struct{ global, disabled string }{{`"codex"`, `["codex"]`}, {`"unknown"`, `[]`}} {
		for key, value := range map[string]string{"default_provider": tc.global, "disabled_providers": tc.disabled} {
			if _, err := f.store.Writer.Exec(`INSERT INTO settings(key,value_json) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`, key, value); err != nil {
				t.Fatal(err)
			}
		}
		seen = ""
		_, err := host.RunAgent(context.Background(), protocol.AgentRunRequest{Prompt: "fixture"})
		if !errors.Is(err, marker) || seen != "claude" {
			t.Fatalf("default resolution %s disabled %s: provider=%s error=%v", tc.global, tc.disabled, seen, err)
		}
	}
}

func TestHandlesOnlyActualSourceRouteShapes(t *testing.T) {
	for _, path := range []string{"/api/v1/plugin-host/unknown", "/api/v1/plugin-host/repos/", "/api/v1/plugin-admin/fixture/unknown", "/api/v1/plugin-admin/fixture/", "/api/v1/plugins/fixture/", "/plugins/fixture/unmatched"} {
		if Handles(path) {
			t.Errorf("plugin boundary swallowed fallback path %s", path)
		}
	}
	for _, path := range []string{"/api/v1/plugins", "/api/v1/plugins/fixture", "/api/v1/plugins/fixture/health", "/api/v1/plugin-admin/install", "/api/v1/plugin-host/repos", "/plugins/fixture/ui/", "/api/v1/users/user/plugin-grants", "/api/v1/auth/capabilities"} {
		if !Handles(path) {
			t.Errorf("source plugin route missing %s", path)
		}
	}
}
