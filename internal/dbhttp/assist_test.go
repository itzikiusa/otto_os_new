package dbhttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/dbviewer"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillinline"
)

func TestAssistToolPublicExtractorBeforeKeyWithoutBearerResolver(t *testing.T) {
	_, _, db, _ := fixture(t)
	h := must(NewAssistTool(must(dbviewer.NewAssistRegistry(db))))
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/api/v1/db-assist/missing/query", `{"sql":1}`, 422},
		{"POST", "/api/v1/db-assist/missing/query", `{"sql":"GET fixture"}`, 404},
		{"POST", "/api/v1/db-assist/%FF/query", `{}`, 400},
		{"GET", "/api/v1/db-assist/missing/query", ``, 405},
	} {
		request := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		if response.Code != c.status {
			t.Fatal(c, response.Code, response.Body.String())
		}
	}
}

func TestAssistHTTPActualManagedPTYAndPublicNativeRedisLoop(t *testing.T) {
	h, db, id, call := redisHTTPFixture(t)
	home, data, work := t.TempDir(), t.TempDir(), t.TempDir()
	_, e := h.o.Store.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='w'`, work)
	ok(t, e)
	_, e = h.o.Store.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('alice','agents','edit')`)
	ok(t, e)
	bus := must(events.NewBus(128))
	t.Cleanup(bus.Close)
	program := filepath.Join(t.TempDir(), "private-http-agent")
	ok(t, os.WriteFile(program, []byte(`#!/bin/sh
printf 'private fixture ready\n'
while IFS= read -r line; do
 case "$line" in *'OTTO FINAL REPLY:'*)
  target=$(printf '%s' "$line" | sed 's/.*atomically rename it to \([^ ]*\) as your FINAL.*/\1/')
  printf 'GET fixture\n' > ANSWER.sql
  printf 'private HTTP note\n' > NOTE.txt
  printf 'private HTTP summary\n' > SUMMARY.md
  printf '{"reply":"private reply"}' > "$target.tmp"
  mv "$target.tmp" "$target"
  printf 'published\n'
 ;; esac
done
`), 0700))
	providers := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: program, Args: []string{"fresh", "{sid}"}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{LookupEnv: func(key string) (string, bool) {
		switch key {
		case "HOME":
			return home, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(h.o.Store), bus, providers, sessionmanager.Options{DataDir: data, Home: home})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _, e := manager.ShutdownForRestart(ctx)
		ok(t, e)
	})
	registry := must(dbviewer.NewAssistRegistry(db))
	h.o.Assistant = must(dbviewer.NewAssistant(dbviewer.AssistantOptions{Registry: registry, Manager: manager, Turns: agentrun.NewService(manager), Providers: must(providerresolve.New(h.o.Store, providers)), Skills: must(skillinline.New(contextengine.NewLibrary(filepath.Join(data, "context")), home)), Events: bus, DataDir: data, Home: home, Port: 17777}))
	response := call("alice", "POST", "/connections/"+id+"/db/assist", `{"question":"private HTTP question","provider":"fixture","node":"kdb:3"}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var legacy map[string]json.RawMessage
	ok(t, json.Unmarshal(response.Body.Bytes(), &legacy))
	if _, present := legacy["client_request_id"]; present {
		t.Fatal("legacy response gained correlation field", response.Body.String())
	}
	var result dbviewer.AssistResponse
	ok(t, json.Unmarshal(response.Body.Bytes(), &result))
	if result.SQL != "GET fixture" || result.Note != "private HTTP note" || result.SessionID == "" {
		t.Fatal(result)
	}
	q := must(os.ReadFile(filepath.Join(data, "db_assist", result.AssistID, "q")))
	key := ""
	for _, line := range strings.Split(string(q), "\n") {
		if raw, ok := strings.CutPrefix(line, `KEY="`); ok {
			key = strings.TrimSuffix(raw, `"`)
		}
	}
	if key == "" {
		t.Fatal("fixture q key absent")
	}
	public := must(NewAssistTool(registry))
	request := httptest.NewRequest("POST", "/api/v1/db-assist/"+result.AssistID+"/query", strings.NewReader(`{"sql":"GET fixture"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-assist-key", key)
	tool := httptest.NewRecorder()
	public.ServeHTTP(tool, request)
	if tool.Code != 200 || !strings.Contains(tool.Body.String(), "db3 fixture@example.com") {
		t.Fatal(tool.Code, tool.Body.String())
	}
	response = call("alice", "POST", "/connections/"+id+"/db/assist/"+result.AssistID+"/summary", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), "private HTTP summary") {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "DELETE", "/connections/"+id+"/db/assist/"+result.AssistID, "")
	if response.Code != 200 || response.Body.String() != `{"ok":true}` {
		t.Fatal(response.Code, response.Body.String())
	}
	t.Run("correlation crosses actual request extraction managed agent and event publication", func(t *testing.T) {
		const nonce = "gui-owning-window"
		sub := bus.Subscribe()
		defer sub.Close()
		response := call("alice", "POST", "/connections/"+id+"/db/assist", `{"question":"correlated HTTP question","provider":"fixture","node":"kdb:3","client_request_id":"gui-owning-window"}`)
		if response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
		var correlated dbviewer.AssistResponse
		ok(t, json.Unmarshal(response.Body.Bytes(), &correlated))
		if correlated.ClientRequestID != nonce || correlated.AssistID == "" || correlated.SessionID == "" || correlated.SQL != "GET fixture" || correlated.Note != "private HTTP note" {
			t.Fatal(correlated)
		}
		started, updated := false, false
		for {
			event, err := sub.TryRecv()
			if err == events.ErrEmpty {
				break
			}
			ok(t, err)
			switch value := event.(type) {
			case events.DbAssistSessionStarted:
				if value.ClientRequestID != nonce || value.ConnectionID != id || value.AssistID != correlated.AssistID || value.SessionID != correlated.SessionID || value.WorkspaceID != "w" {
					t.Fatal(value, correlated)
				}
				started = true
			case events.DbAssistUpdated:
				if value.ClientRequestID != nonce || value.ConnectionID != id || value.AssistID != correlated.AssistID || value.WorkspaceID != "w" || value.SQL != correlated.SQL || value.Note != correlated.Note {
					t.Fatal(value, correlated)
				}
				updated = true
			}
		}
		if !started || !updated {
			t.Fatal("missing actual correlated started/answer events")
		}
		response = call("alice", "DELETE", "/connections/"+id+"/db/assist/"+correlated.AssistID, "")
		if response.Code != 200 || response.Body.String() != `{"ok":true}` {
			t.Fatal(response.Code, response.Body.String())
		}
	})

}

func TestAssistAuthenticatedRoutesRetainSourceExtraction(t *testing.T) {
	adapter, _, call := handlerFixture(t)
	var id string
	ok(t, adapter.(*handler).o.Store.Reader.QueryRow(`SELECT id FROM connections LIMIT 1`).Scan(&id))
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/connections/" + id + "/db/assist", `{"question":1}`, 422},
		{"POST", "/connections/" + id + "/db/assist", `{"question":"x"}`, 400},
		{"POST", "/connections/" + id + "/db/assist/missing/summary", ``, 400},
		{"DELETE", "/connections/" + id + "/db/assist/missing", ``, 400},
		{"POST", "/connections/" + id + "/db/explain-with-agent", `{"content":1}`, 422},
		{"POST", "/connections/" + id + "/db/explain-with-agent", `{"content":"x"}`, 400},
	} {
		response := call("alice", c.method, c.path, c.body)
		if response.Code != c.status {
			t.Fatal(c, response.Code, response.Body.String())
		}
	}
}
