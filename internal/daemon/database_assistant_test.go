package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/dbviewer"
	"otto/internal/events"
	"otto/internal/hostguard"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
)

func TestDatabaseAssistantCompositionRequiresBoundOriginAndExplicitHome(t *testing.T) {
	f := composedDatabaseFixture(t)
	library := contextengine.NewLibrary(filepath.Join(t.TempDir(), "library"))
	providers := meta.NewRegistry(nil, meta.Host{})
	for _, origin := range []string{"", "http://127.0.0.1", "http://127.0.0.1:0", "http://127.0.0.1:65536", "http://127.0.0.1:7700/path"} {
		runtime, err := composeDatabaseAssistant(context.Background(), f.boot.store, f.runtime, f.boot.app.sessions, providers, f.boot.app.eventBus, library, origin, f.boot.options)
		if err == nil || runtime != nil {
			t.Fatalf("unbound origin %q accepted", origin)
		}
	}
	options := f.boot.options
	options.Home = nil
	if r, err := composeDatabaseAssistant(context.Background(), f.boot.store, f.runtime, f.boot.app.sessions, providers, f.boot.app.eventBus, library, "http://127.0.0.1:17777", options); err == nil || r != nil {
		t.Fatal("implicit real HOME accepted")
	}
}

func TestDatabaseAssistantCompositionActualPTYRedisAndPublicKeyRoute(t *testing.T) {
	t.Parallel()
	f := composedDatabaseFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	home := t.TempDir()
	program := filepath.Join(t.TempDir(), "private-db-assistant")
	script := `#!/bin/sh
printf 'private fixture ready\n'
hang=0
while IFS= read -r line; do
 case "$line" in *HANG*) hang=1 ;; esac
 case "$line" in *'OTTO FINAL REPLY:'*)
  if [ "$hang" = 1 ]; then continue; fi
  target=$(printf '%s' "$line" | sed 's/.*atomically rename it to \([^ ]*\) as your FINAL.*/\1/')
  printf 'GET key\n' > ANSWER.sql
  printf 'private composed note\n' > NOTE.txt
  printf '{"reply":"private reply"}' > "$target.tmp"
  mv "$target.tmp" "$target"
  printf 'published\n'
 ;; esac
done
`
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	providers := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: program, Args: []string{"fresh", "{sid}"}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{LookupEnv: func(name string) (string, bool) {
		switch name {
		case "HOME":
			return home, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	dir, err := ownedStateDirectory(ctx, f.boot.store)
	if err != nil {
		t.Fatal(err)
	}
	manager := sessionmanager.New(sessionsrepo.New(f.boot.store), f.boot.app.eventBus, providers, sessionmanager.Options{Home: home, DataDir: dir})
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _, err := manager.ShutdownForRestart(stop)
		if err != nil {
			t.Error(err)
		}
	})
	library := contextengine.NewLibrary(filepath.Join(dir, "library"))
	if err := library.PutSkill("db-redis", "private source-owned DB skill"); err != nil {
		t.Fatal(err)
	}
	options := f.boot.options
	options.Home = func() (string, bool) { return home, true }
	var public http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { public.ServeHTTP(w, r) }))
	defer server.Close()
	runtime, err := composeDatabaseAssistant(ctx, f.boot.store, f.runtime, manager, providers, f.boot.app.eventBus, library, server.URL, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.runtime.Close(); err != nil {
			t.Error(err)
		}
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	})
	hostOptions := options.HostOptions
	hostOptions.Settings = decodedSettings{repo: settings.New(f.boot.store)}
	guard := hostguard.New(hostOptions)
	public = guard.CORS(guard.Middleware(runtime.public))
	provider := "fixture"
	result, err := runtime.assistant.Turn(ctx, f.connection, f.owner, dbviewer.AssistRequest{Question: "private composition", Provider: &provider})
	if err != nil {
		t.Fatal(err)
	}
	if result.SQL != "GET key" || result.Note != "private composed note" || result.SessionID == "" {
		t.Fatal(result)
	}
	q, err := os.ReadFile(filepath.Join(dir, "db_assist", result.AssistID, "q"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(q), strings.TrimPrefix(server.URL, "http://127.0.0.1:")) {
		t.Fatal("tool script lost actual bound port")
	}
	key := ""
	for _, line := range strings.Split(string(q), "\n") {
		if value, ok := strings.CutPrefix(line, `KEY="`); ok {
			key = strings.TrimSuffix(value, `"`)
		}
	}
	if key == "" {
		t.Fatal("actual private registry key absent")
	}
	path := server.URL + "/api/v1/db-assist/" + result.AssistID + "/query"
	for _, test := range []struct {
		key, sql string
		status   int
	}{{"", "GET key", 401}, {key, "GET key", 200}, {key, "SET key forbidden", 200}} {
		request, err := http.NewRequestWithContext(ctx, "POST", path, strings.NewReader(`{"sql":`+string(mustAssistJSON(t, test.sql))+`}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("x-assist-key", test.key)
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var body dbviewer.AssistQueryResult
		err = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if response.StatusCode != test.status {
			t.Fatalf("public key route %d", response.StatusCode)
		}
		if test.key != "" {
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(test.sql, "SET") {
				if body.Error == nil || !strings.Contains(*body.Error, "read-only") {
					t.Fatal(body)
				}
			} else if len(body.Rows) != 1 || body.Error != nil {
				t.Fatal(body)
			}
		}
	}
	// Source assistant policy requires host-agent permission in addition to database
	// view/workspace membership; the composed service must retain that check.
	viewer, err := auth.New(f.boot.store).Authenticate(ctx, f.viewerToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.assistant.Turn(ctx, f.connection, viewer.EffectiveUser, dbviewer.AssistRequest{Question: "denied", Provider: &provider}); err == nil {
		t.Fatal("viewer launched host agent")
	}
	sub := f.boot.app.eventBus.Subscribe()
	defer sub.Close()
	pending := make(chan error, 1)
	go func() {
		_, err := runtime.assistant.Turn(ctx, f.connection, f.owner, dbviewer.AssistRequest{Question: "HANG private lifetime", Provider: &provider})
		pending <- err
	}()
	for {
		event, err := sub.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := event.(events.DbAssistSessionStarted); ok {
			break
		}
	}
	// Database ownership cancels the actual admitted turn; only then may the
	// retained agent-run cleanup be joined, before the manager/store disappears.
	if err := f.runtime.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-pending:
		if err == nil {
			t.Fatal("blocked turn fabricated success on shutdown")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("DB Close left assistant operation alive")
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("assistant teardown closed borrowed state", err)
	}

}
func mustAssistJSON(t *testing.T, value string) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
