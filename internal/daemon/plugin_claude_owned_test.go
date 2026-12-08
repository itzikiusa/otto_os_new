package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/meta"
	"otto/internal/plugins/httpapi"
	"otto/internal/plugins/protocol"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Root-only: actual plugin-token HTTP -> borrowed Orchestrator -> private PTY
// -> source-shaped transcript. No sidecar/provider/profile is installed or used.
func TestCoordinatorPluginClaudeActualHTTPTranscriptAndOwnedJoin(t *testing.T) {
	if os.Getenv("OTTO_PLUGIN_TEST_PRIVATE_PTY") != "1" {
		t.Skip("coordinator-only actual private PTY")
	}
	for _, finish := range []string{"close", "parent-cancel"} {
		t.Run(finish, func(t *testing.T) {
			f := newNotificationHostFixture(t)
			home, cwd := t.TempDir(), t.TempDir()
			executable, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
			wrapper := filepath.Join(t.TempDir(), "private plugin claude")
			script := "#!/bin/sh\nexport OTTO_DAEMON_ORCHESTRATOR_FIXTURE=1\nexport GORACE=atexit_sleep_ms=0\nprintf '%s\\0' \"$@\" > \"$HOME/plugin-claude-argv\"\nexec " + quote(executable) + " -test.run='^TestDaemonOrchestratorPrivatePTYProcess$' -- \"$@\"\n"
			if e = os.WriteFile(wrapper, []byte(script), 0700); e != nil {
				t.Fatal(e)
			}
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			options := BootOptions{Home: func() (string, bool) { return home, true }, ProviderHost: meta.Host{LookupEnv: func(k string) (string, bool) {
				switch k {
				case "CLAUDE_BIN":
					return wrapper, true
				case "PATH":
					return "/usr/bin:/bin", true
				}
				return "", false
			}}}
			runtime, e := composeOrchestrator(parent, options)
			if e != nil {
				t.Fatal(e)
			}
			defer runtime.Close()
			adapter, e := httpapi.NewOrchestratorClaude(runtime.orchestrator)
			if e != nil {
				t.Fatal(e)
			}
			server := httptest.NewUnstartedServer(nil)
			options.pluginHostAPI = "http://" + server.Listener.Addr().String() + "/api/v1/plugin-host"
			options.PluginsHome = filepath.Join(f.dir, "private-plugin-home")
			options.PluginAgents = httpapi.HeadlessAgents{Claude: adapter}
			manager, handler, e := composePlugins(f.store, f.tokens, access.NewGrantsRepo(f.store), f.dir, options)
			if e != nil {
				t.Fatal(e)
			}
			defer manager.Close()
			registry := manager.Registry()
			_, e = registry.Upsert(context.Background(), protocol.Record{Slug: "private-ai", Name: "Private AI", Source: t.TempDir(), Exec: []string{"never-launched"}, Token: "private-test-token", Health: "/health", InstalledAt: "2026-01-01T00:00:00Z"})
			if e != nil {
				t.Fatal(e)
			}
			if e = registry.SetEnabled(context.Background(), "private-ai", true); e != nil {
				t.Fatal(e)
			}
			server.Config.Handler = handler
			server.Start()
			defer func() {
				cancel()
				runtime.Close()
				server.Close()
			}()
			client := server.Client()
			client.Timeout = 15 * time.Second
			defer client.CloseIdleConnections()
			request := func(prompt string, provider *string) (int, []byte, error) {
				raw, _ := json.Marshal(protocol.AgentRunRequest{Prompt: prompt, Cwd: &cwd, Model: func() *string { x := "  private-model  "; return &x }(), Provider: provider})
				req, _ := http.NewRequest("POST", server.URL+"/api/v1/plugin-host/agents/run", bytes.NewReader(raw))
				req.Header.Set("Authorization", "Bearer private-test-token")
				req.Header.Set("Content-Type", "application/json")
				res, e := client.Do(req)
				if e != nil {
					return 0, nil, e
				}
				defer res.Body.Close()
				body, e := io.ReadAll(res.Body)
				return res.StatusCode, body, e
			}
			for _, provider := range []*string{nil, func() *string { x := "claude"; return &x }()} {
				prompt := "private plugin full prompt\nsecond line"
				code, body, e := request(prompt, provider)
				if e != nil || code != 200 {
					t.Fatalf("actual plugin Claude request: code=%d body=%s error=%v", code, body, e)
				}
				var reply protocol.AgentRunResponse
				if e = json.Unmarshal(body, &reply); e != nil || reply.Text != "SELECT private_fixture" {
					t.Fatal("actual transcript reply lost", reply, e)
				}
				raw, e := os.ReadFile(filepath.Join(home, "captured-turn"))
				if e != nil {
					t.Fatal(e)
				}
				var captured map[string]string
				if e = json.Unmarshal(raw, &captured); e != nil {
					t.Fatal(e)
				}
				realCWD, e := filepath.EvalSymlinks(cwd)
				if e != nil {
					t.Fatal(e)
				}
				if captured["cwd"] != realCWD || captured["prompt"] != "\x1b[200~"+prompt+"\x1b[201~" {
					t.Fatal("source full prompt/cwd not forwarded", captured)
				}
				argv, e := os.ReadFile(filepath.Join(home, "plugin-claude-argv"))
				if e != nil {
					t.Fatal(e)
				}
				if !bytes.Contains(argv, []byte("--model\x00private-model\x00")) {
					t.Fatal("source model argv lost")
				}
			}
			var count int
			if e = f.store.Reader.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&count); e != nil || count != 0 {
				t.Fatal("fresh source runner invented managed Session rows", count, e)
			}
			done := make(chan struct {
				code int
				body []byte
				err  error
			}, 1)
			go func() {
				code, body, e := request("HANG private plugin turn", nil)
				done <- struct {
					code int
					body []byte
					err  error
				}{code, body, e}
			}()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, e = os.Stat(filepath.Join(home, "blocked-turn")); e == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("actual private PTY did not receive hanging prompt")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if finish == "parent-cancel" {
				cancel()
			}
			closed := make(chan struct{})
			go func() { runtime.Close(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Fatal("borrowed runner Close did not join actual plugin turn")
			}
			select {
			case result := <-done:
				if result.err != nil || result.code != 500 {
					t.Fatalf("canceled actual turn must fail HTTP: %d %s %v", result.code, result.body, result.err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("host request survived actual owned join")
			}
			if code, _, e := request("after close", nil); e != nil || code != 500 {
				t.Fatal("closed shared runner admitted a plugin turn", code, e)
			}
			if e = f.store.Reader.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&count); e != nil || count != 0 {
				t.Fatal("borrowed Store closed or session ownership broadened", count, e)
			}
		})
	}
}
