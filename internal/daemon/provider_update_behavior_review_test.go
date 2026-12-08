package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type providerUpdateCapture struct {
	req       sessionmanager.CreateRequest
	workspace workspaces.Workspace
	owner     string
	override  *pty.CommandSpec
}

func providerUpdateControlledFixture(t *testing.T) (*bootFixture, string, workspaces.Workspace, chan providerUpdateCapture, chan string) {
	t.Helper()
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "controlled-provider-owner", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Controlled providers", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	r := f.app.providerUpdate
	r.registry.Reload(map[string]any{"fixture": map[string]any{"cmd": "never-executed", "update_command": "printf controlled-fixture"}})
	captures := make(chan providerUpdateCapture, 16)
	inputs := make(chan string, 16)
	r.create = func(ctx context.Context, w workspaces.Workspace, u string, req sessionmanager.CreateRequest, override *pty.CommandSpec) (sessionmodel.Session, error) {
		captures <- providerUpdateCapture{req, w, u, override}
		return sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: w.ID, Kind: req.Kind, Provider: *req.Provider, Title: *req.Title, CWD: w.RootPath, CreatedBy: u, Meta: json.RawMessage(`{}`)})
	}
	r.input = func(ctx context.Context, id, user string, scoped, initiated bool, data []byte) error {
		if scoped || !initiated {
			t.Error("incorrect source input flags")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		inputs <- string(data)
		return nil
	}
	return f, token, ws, captures, inputs
}
func TestProviderUpdateControlledSessionAndExactCompoundCommands(t *testing.T) {
	f, token, ws, captures, inputs := providerUpdateControlledFixture(t)
	r := f.app.providerUpdate
	var delays atomic.Int32
	r.wait = func(ctx context.Context, d time.Duration) error {
		if d != 800*time.Millisecond {
			t.Error(d)
		}
		delays.Add(1)
		return ctx.Err()
	}
	path := "/api/v1/workspaces/" + ws.ID + "/providers/update"
	for _, body := range []string{`{"provider":"fixture","title":"ignored","cwd":"/ignored"}`, `["fixture"]`, `{"Provider":"ignored","provider":"fixture"}`} {
		response := call(t, f.app.handler, "POST", path, body, token, nil)
		status(t, response, 200)
		captured := <-captures
		if captured.req.Kind != sessionmodel.Agent || captured.req.Provider == nil || *captured.req.Provider != "shell" || captured.req.Title == nil || *captured.req.Title != "Update CLIs" || captured.req.CWD != nil || captured.req.ConnectionID != nil || captured.req.Model != nil || captured.req.Meta != nil || captured.override != nil || captured.workspace.ID != ws.ID {
			t.Fatalf("source request mismatch %#v", captured)
		}
		select {
		case input := <-inputs:
			if input != "printf controlled-fixture\n" {
				t.Fatal(input)
			}
		case <-time.After(time.Second):
			t.Fatal("input not delivered")
		}
		id := jsonBody(t, response)["id"].(string)
		stored, e := sessionsrepo.New(f.store).Get(context.Background(), id)
		if e != nil || stored.Title != "Update CLIs" || stored.Provider != "shell" || stored.CWD != ws.RootPath {
			t.Fatalf("stored source session: %#v %v", stored, e)
		}
	}
	all := r.registry.UpdateCommands()
	commands := make([]string, 0, len(all))
	for _, p := range all {
		commands = append(commands, p.Command)
	}
	for _, body := range []string{`{}`, `[]`, `{"provider":null}`} {
		status(t, call(t, f.app.handler, "POST", path, body, token, nil), 200)
		<-captures
		select {
		case input := <-inputs:
			if input != strings.Join(commands, "; echo; ")+"\n" {
				t.Fatal(input)
			}
		case <-time.After(time.Second):
			t.Fatal("all-provider input missing")
		}
	}
	if delays.Load() != 6 {
		t.Fatal(delays.Load())
	}
}
func TestProviderUpdateSourceExtractionAndWorkspaceFeatureAuthority(t *testing.T) {
	f, token, ws, _, _ := providerUpdateControlledFixture(t)
	r := f.app.providerUpdate
	r.wait = func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	path := "/api/v1/workspaces/" + ws.ID + "/providers/update"
	for _, c := range []struct {
		body   string
		status int
	}{{`{"provider":false}`, 422}, {`{"provider":"fixture","provider":"fixture"}`, 422}, {`{`, 400}, {`null`, 422}} {
		status(t, call(t, f.app.handler, "POST", path, c.body, token, nil), c.status)
	}
	status(t, call(t, f.app.handler, "POST", path, `{}`, token, func(q *http.Request) { q.Header.Del("Content-Type") }), 415)
	user, userToken := seedAccount(t, f, "provider-editor", false)
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, userToken, nil), 403)
	if e := r.policy.grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, userToken, nil), 403)
	if e := workspaces.New(f.store).SetMember(context.Background(), ws.ID, user.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, userToken, nil), 200)
	if e := workspaces.New(f.store).SetMember(context.Background(), ws.ID, user.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, userToken, nil), 403)
	status(t, call(t, f.app.handler, "GET", path, "", userToken, nil), 405)
}
func TestProviderUpdateDelayedTokenRevocationAndCloseJoin(t *testing.T) {
	for _, mode := range []string{"revoked", "close", "canceled-request"} {
		t.Run(mode, func(t *testing.T) {
			f, token, ws, captures, inputs := providerUpdateControlledFixture(t)
			r := f.app.providerUpdate
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			r.wait = func(ctx context.Context, d time.Duration) error {
				close(entered)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
					return nil
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			path := "/api/v1/workspaces/" + ws.ID + "/providers/update"
			response := call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, token, func(q *http.Request) { *q = *q.WithContext(ctx) })
			status(t, response, 200)
			<-captures
			<-entered
			if mode == "revoked" {
				if e := auth.New(f.store).Revoke(context.Background(), token); e != nil {
					t.Fatal(e)
				}
			}
			if mode == "canceled-request" {
				cancel()
			}
			if mode == "close" {
				r.Close()
			} else {
				once.Do(func() { close(release) })
				r.jobs.Wait()
			}
			if mode == "canceled-request" {
				select {
				case <-inputs:
				default:
					t.Fatal("accepted delayed input incorrectly bound to completed HTTP request")
				}
			} else {
				select {
				case input := <-inputs:
					t.Fatal("denied job wrote input", input)
				default:
				}
			}
			r.Close()
			status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, token, nil), 503)
		})
	}
}
func TestProviderUpdateManagedRootSourceRestrictions(t *testing.T) {
	f, token, ws, _, _ := providerUpdateControlledFixture(t)
	r := f.app.providerUpdate
	r.wait = func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	actor, e := auth.New(f.store).Authenticate(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "fixture", Title: "Controlled managed", CWD: ws.RootPath, CreatedBy: actor.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), actor.EffectiveUser.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/providers/update"
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, managed, nil), 403)
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{}' WHERE id=?`, row.ID); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, managed, nil), 200)
	mcp, e := auth.New(f.store).IssueMCPToken(context.Background(), actor.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, mcp, nil), 403)
	share, _, e := auth.New(f.store).IssueShareToken(context.Background(), actor.EffectiveUser.ID, row.ID, auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, share, nil), 403)
	r.create = func(context.Context, workspaces.Workspace, string, sessionmanager.CreateRequest, *pty.CommandSpec) (sessionmodel.Session, error) {
		return sessionmodel.Session{}, errors.New("controlled manager refuses")
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, token, nil), 500)
}

func TestProviderUpdateCloseJoinsInFlightOriginalInput(t *testing.T) {
	f, token, ws, _, _ := providerUpdateControlledFixture(t)
	r := f.app.providerUpdate
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	r.wait = func(context.Context, time.Duration) error { return nil }
	r.input = func(context.Context, string, string, bool, bool, []byte) error { close(entered); <-release; return nil }
	path := "/api/v1/workspaces/" + ws.ID + "/providers/update"
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, token, nil), 200)
	<-entered
	closed := make(chan struct{})
	go func() { r.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned before original input callback joined")
	case <-time.After(20 * time.Millisecond):
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, token, nil), 503)
	once.Do(func() { close(release) })
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close failed to join released input")
	}
}
func TestProviderUpdateCanceledCreateCannotQueueInput(t *testing.T) {
	f, token, ws, _, inputs := providerUpdateControlledFixture(t)
	r := f.app.providerUpdate
	entered := make(chan struct{})
	r.create = func(ctx context.Context, _ workspaces.Workspace, _ string, _ sessionmanager.CreateRequest, _ *pty.CommandSpec) (sessionmodel.Session, error) {
		close(entered)
		<-ctx.Done()
		return sessionmodel.Session{}, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	completed := make(chan struct{})
	go func() {
		defer close(completed)
		call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/providers/update", `{"provider":"fixture"}`, token, func(q *http.Request) { *q = *q.WithContext(ctx) })
	}()
	<-entered
	cancel()
	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("canceled create handler not joined")
	}
	r.Close()
	select {
	case input := <-inputs:
		t.Fatal("canceled create queued input", input)
	default:
	}
}
func TestProviderUpdateEmptyCommandsAndDisabledSelectionSourceParity(t *testing.T) {
	f, token, ws, _, _ := providerUpdateControlledFixture(t)
	r := f.app.providerUpdate
	r.wait = func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	path := "/api/v1/workspaces/" + ws.ID + "/providers/update"
	r.registry.SetDisabled([]string{"fixture"})
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, token, nil), 200)
	overrides := map[string]any{}
	for _, name := range []string{"claude", "codex", "agy", "fixture"} {
		overrides[name] = map[string]any{"cmd": "never-executed", "update_command": ""}
	}
	r.registry.Reload(overrides)
	response := call(t, f.app.handler, "POST", path, `{}`, token, nil)
	status(t, response, 400)
	if !strings.Contains(response.Body.String(), "no providers have an update command configured") {
		t.Fatal(response.Body.String())
	}
}

func TestProviderUpdateActualApplicationCloseCancelsQueue(t *testing.T) {
	f, token, ws, _, inputs := providerUpdateControlledFixture(t)
	r := f.app.providerUpdate
	entered := make(chan struct{})
	r.wait = func(ctx context.Context, _ time.Duration) error { close(entered); <-ctx.Done(); return ctx.Err() }
	path := "/api/v1/workspaces/" + ws.ID + "/providers/update"
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, token, nil), 200)
	<-entered
	f.app.Close()
	select {
	case input := <-inputs:
		t.Fatal("application Close allowed delayed input", input)
	default:
	}
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"fixture"}`, token, nil), 503)
}
