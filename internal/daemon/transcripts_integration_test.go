package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/transcript/filecache"
	"otto/internal/workgraph"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func privateTranscriptBoot(t *testing.T) *bootFixture {
	t.Helper()
	home := t.TempDir()
	return integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
}
func TestDaemonTranscriptRealLookupAndViewerMethodPolicy(t *testing.T) {
	t.Parallel()
	f := privateTranscriptBoot(t)
	ctx := context.Background()
	root, rootToken := seedAccount(t, f, "transcript-root", true)
	owner, token := seedAccount(t, f, "transcript-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Private transcript", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, owner.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "source fixture", CWD: ws.RootPath, CreatedBy: owner.ID, Meta: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/sessions/" + row.ID + "/transcript"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	missing := call(t, f.app.handler, "GET", "/api/v1/sessions/e2e-probe/transcript", "", rootToken, nil)
	status(t, missing, 404)
	if missing.Header().Get("Content-Type") != "application/json" || missing.Body.String() != `{"code":"not_found","message":"not found: session"}` {
		t.Fatalf("actual stale probe %s %s", missing.Header(), missing.Body.String())
	}
	w := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"unavailable_reason":"no_provider_session_id"`) {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.app.handler, "HEAD", path, "", token, nil)
	status(t, w, 403)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD emitted body")
	}
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	w = call(t, f.app.handler, "HEAD", path, "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD emitted body")
	}
	w = call(t, f.app.handler, "BREW", path, "", rootToken, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Header())
	}
}
func TestDaemonTranscriptFoldsActualPTYGeneratedPrivateFile(t *testing.T) {
	t.Parallel()
	f := privateTranscriptBoot(t)
	ctx := context.Background()
	owner, token := seedAccount(t, f, "pty-transcript-root", true)
	home := t.TempDir()
	ws, err := workspaces.New(f.store).Create(ctx, "Private transcript PTY", home, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "private-transcript.jsonl")
	provider := "shell"
	command := `printf '%s\n' '{"type":"user","message":{"content":"actual private PTY transcript"}}' > "$TRANSCRIPT"; printf 'TRANSCRIPT_READY\n'; while IFS= read -r line; do printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"actual PTY appended reply"},{"type":"tool_use","id":"actual-write","name":"Write","input":{"file_path":"/private/synthetic-pty-report.md","content":"fixture"}}]}}' >> "$TRANSCRIPT"; done`
	row, err := f.app.sessions.Create(ctx, ws, owner.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{"nested_provider":"claude"}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", command}, CWD: &home, Env: [][2]string{{"HOME", home}, {"HISTFILE", "/dev/null"}, {"TRANSCRIPT", path}}})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if b, e := os.ReadFile(path); e == nil && len(b) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("PTY did not create private transcript")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := sessionsrepo.New(f.store).SetTranscriptPath(ctx, row.ID, path); err != nil {
		t.Fatal(err)
	}
	url := "/api/v1/sessions/" + row.ID + "/transcript"
	w := call(t, f.app.handler, "GET", url, "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "actual private PTY transcript") {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.app.handler, "POST", "/api/v1/sessions/"+row.ID+"/input", `{"text":"append","submit":true}`, token, nil)
	status(t, w, 200)
	deadline = time.Now().Add(4 * time.Second)
	for {
		w = call(t, f.app.handler, "GET", url, "", token, nil)
		status(t, w, 200)
		if strings.Contains(w.Body.String(), "actual PTY appended reply") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("live transcript did not fold PTY append", w.Body.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		w = call(t, f.app.handler, "GET", "/api/v1/sessions/"+row.ID+"/artifacts", "", token, nil)
		status(t, w, 200)
		item, err := f.app.transcripts.graph.Repo().FindBySource(ctx, ws.ID, workgraph.KindSession, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		mirrored := false
		if item != nil {
			arts, err := f.app.transcripts.graph.Repo().ArtifactsFor(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range arts {
				if a.Kind == workgraph.ArtifactFile && a.Reference != nil && *a.Reference == "/private/synthetic-pty-report.md" {
					mirrored = true
				}
			}
		}
		if mirrored {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual session projector/mirror did not persist PTY-discovered artifact")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.app.Close()
	if f.app.sessions.IsLive(row.ID) {
		t.Fatal("owned PTY retained after close")
	}
}

func TestDaemonTranscriptCloseJoinsFoldBeforeManagerAndClosesAdmissions(t *testing.T) {
	t.Parallel()
	f := privateTranscriptBoot(t)
	ctx := context.Background()
	owner, _ := seedAccount(t, f, "close-transcript-root", true)
	home := t.TempDir()
	ws, err := workspaces.New(f.store).Create(ctx, "Private close", home, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	provider := "shell"
	row, err := f.app.sessions.Create(ctx, ws, owner.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &home, Env: [][2]string{{"HOME", home}, {"HISTFILE", "/dev/null"}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "cache.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	waiterCtx, cancel := context.WithCancel(ctx)
	waiter := make(chan struct{})
	go func() {
		defer close(waiter)
		_, _ = f.app.transcripts.cache.Get(waiterCtx, filecache.Key{Path: path, Provider: transcript.ProviderClaude}, func() (*filecache.Snapshot, error) { close(started); <-release; return &filecache.Snapshot{}, nil })
	}()
	<-started
	cancel()
	<-waiter
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	early := false
	select {
	case <-closed:
		early = true
	case <-time.After(30 * time.Millisecond):
	}
	stillLive := f.app.sessions.IsLive(row.ID)
	close(release)
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("daemon Close did not join owned services")
	}
	if early || !stillLive {
		t.Fatalf("manager/store teardown overtook actual admitted fold: closed=%v managerLive=%v", early, stillLive)
	}
	if f.app.sessions.IsLive(row.ID) {
		t.Fatal("manager process retained")
	}
	if f.app.transcripts.index.Spawn(nil) || f.app.transcripts.nudge.ScheduleSession(row.ID) || f.app.transcripts.mirror.ScheduleAll(row, nil) {
		t.Fatal("closed background admission accepted")
	}
	if _, err := f.app.transcripts.cache.Get(ctx, filecache.Key{Path: path, Provider: transcript.ProviderClaude}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("cache admission", err)
	}
	// The application borrows the store; teardown joins before its caller closes it.
	if _, err := sessionsrepo.New(f.store).Get(ctx, row.ID); err != nil {
		t.Fatal("borrowed store closed", err)
	}
}

func TestTranscriptPartialConstructionClosesActualProjectorSubscription(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bus, err := events.NewBus(32)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	options := fixtureBootOptions()
	home := t.TempDir()
	options.Home = func() (string, bool) { return home, true }
	policy := authRoutePolicy{store: store, grants: access.NewGrantsRepo(store)}
	// The projector and cache have already been constructed when the real live
	// service refuses a missing borrowed manager. Cleanup must join those owners.
	runtime, err := composeTranscripts(ctx, store, auth.New(store), policy, nil, bus, options)
	if err == nil || runtime != nil || !strings.Contains(err.Error(), "livetail:") {
		t.Fatalf("partial construction %v %v", runtime, err)
	}
	if _, err := bus.Publish(events.TasksUpdated{WorkspaceID: "private"}); !errors.Is(err, events.ErrNoSubscribers) {
		t.Fatalf("projector subscription survived failed construction: %v", err)
	}
	if err := store.Reader.PingContext(ctx); err != nil {
		t.Fatal("borrowed store closed", err)
	}
}

func TestDaemonAllTranscriptRouteFamiliesUseActualAuthenticatedAdapter(t *testing.T) {
	t.Parallel()
	f := privateTranscriptBoot(t)
	routes := []struct{ method, path string }{
		{"GET", "/api/v1/sessions/missing/transcript"}, {"POST", "/api/v1/sessions/missing/transcript/touch"}, {"GET", "/api/v1/sessions/missing/transcript/images/missing"}, {"GET", "/api/v1/sessions/missing/transcript/tool/missing"}, {"GET", "/api/v1/sessions/missing/artifacts"}, {"GET", "/api/v1/sessions/missing/artifacts/missing"}, {"POST", "/api/v1/sessions/missing/tasks"}, {"POST", "/api/v1/sessions/missing/inbox"},
		{"POST", "/api/v1/workspaces/missing/transcript/touch"}, {"GET", "/api/v1/workspaces/missing/history"}, {"GET", "/api/v1/workspaces/missing/history/page"}, {"GET", "/api/v1/workspaces/missing/history/transcript"}, {"GET", "/api/v1/workspaces/missing/history/artifacts"}, {"GET", "/api/v1/workspaces/missing/history/transcript/images/missing"}, {"POST", "/api/v1/workspaces/missing/history/import"}, {"POST", "/api/v1/workspaces/missing/history/rescan"},
	}
	for _, r := range routes {
		w := call(t, f.app.handler, r.method, r.path, "", "", nil)
		status(t, w, 401)
		if w.Header().Get("Content-Type") != "application/json" {
			t.Fatal(r, w.Header())
		}
	}
	_, token := seedAccount(t, f, "escaped-transcript-root", true)
	w := call(t, f.app.handler, "GET", "/api/v1/sessions/e2e%2Fprobe/transcript", "", token, nil)
	status(t, w, 404)
	if w.Body.String() != `{"code":"not_found","message":"not found: session"}` {
		t.Fatal("escaped ID bypassed actual session resolver", w.Body.String())
	}
}
func TestTranscriptEnvironmentHonorsExplicitDiscoveryInjection(t *testing.T) {
	t.Setenv("CODEX_HOME", "/synthetic-inherited-home-must-not-be-scanned")
	options := fixtureBootOptions()
	env := transcriptEnvironment(options)
	if env.CodexHome != nil || env.Explicit != "" || env.Isolated {
		t.Fatalf("inherited profile escaped explicit discovery %#v", env)
	}
	options.ProviderHost.LookupEnv = func(name string) (string, bool) {
		v, ok := map[string]string{"CODEX_HOME": "/synthetic-injected-codex", "OTTO_TRANSCRIPT_ROOTS": "/synthetic-claude:/synthetic-codex", "OTTO_E2E": " true "}[name]
		return v, ok
	}
	env = transcriptEnvironment(options)
	if env.CodexHome == nil || *env.CodexHome != "/synthetic-injected-codex" || env.Explicit != "/synthetic-claude:/synthetic-codex" || !env.Isolated {
		t.Fatal(env)
	}
}
