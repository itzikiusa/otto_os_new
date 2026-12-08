package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/snips"
	"otto/internal/workspaces"
)

const composedSnipsPNG = "iVBORw0KGgoAAAANSUhEUgAAADwAAAAoCAYAAACiu5n/AAAAS0lEQVR4nO3PQQ0AIBDAMIThXwVeQAbJro/913X2vpNavweAgYGBgYGB5wRcD7gecD3gesD1gOsB1wOuB1wPuB5wPeB6wPWA6wHXe+cRy1yXJ5HmAAAAAElFTkSuQmCC"

type snipsFixture struct {
	boot             *bootFixture
	runtime          *snipsRuntime
	handler          http.Handler
	tokens           *auth.Repo
	user, token, dir string
	png              []byte
}

func newSnipsFixture(t *testing.T, capture string) *snipsFixture {
	t.Helper()
	f := integrated(t, nil)
	user, token := seedAccount(t, f, "private-snips-root", true)
	options := f.options
	base := options.ProviderHost.LookupEnv
	options.ProviderHost.LookupEnv = func(key string) (string, bool) {
		if key == "OTTO_E2E" {
			return "1", true
		}
		if key == "OTTO_SNIP_CAPTURE_CMD" {
			return capture, true
		}
		if base != nil {
			return base(key)
		}
		return "", false
	}
	tokens := auth.WithCache(f.store, f.app.cache)
	runtime, err := composeSnips(context.Background(), f.store, tokens, authRoutePolicy{store: f.store, grants: f.app.grants}, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	dir, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	png, err := base64.StdEncoding.DecodeString(composedSnipsPNG)
	if err != nil {
		t.Fatal(err)
	}
	return &snipsFixture{f, runtime, dispatchSnips(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }), runtime), tokens, user.ID, token, dir, png}
}

func (f *snipsFixture) upload(t *testing.T) snips.Snip {
	t.Helper()
	response := call(t, f.handler, "POST", "/api/v1/snips", string(f.png), f.token, func(r *http.Request) { r.Header.Set("Content-Type", "image/png") })
	status(t, response, 200)
	var item snips.Snip
	if err := json.Unmarshal(response.Body.Bytes(), &item); err != nil || item.ID == "" || item.Width != 60 || item.Height != 40 {
		t.Fatal(item, err)
	}
	return item
}

func TestDaemonSnipsActualFilesAnnotationAndPrivateClipboard(t *testing.T) {
	f := newSnipsFixture(t, "exit 1")
	status(t, call(t, f.handler, "GET", "/api/v1/snips", "", "", nil), 401)
	item := f.upload(t)
	if filepath.Dir(item.Path) != filepath.Join(f.dir, "snips") {
		t.Fatal("snip escaped owned store", item.Path)
	}
	for _, path := range []string{item.Path, filepath.Join(f.dir, "snips", "clipboard-last.png")} {
		raw, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(raw, f.png) {
			t.Fatal(path, err)
		}
	}
	image := call(t, f.handler, "GET", "/api/v1/snips/"+item.ID+"/image", "", f.token, nil)
	status(t, image, 200)
	if !bytes.Equal(image.Body.Bytes(), f.png) || image.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("real original not served")
	}
	status(t, call(t, f.handler, "GET", "/api/v1/snips/"+item.ID+"/image", "", f.token, func(r *http.Request) { r.Header.Set("If-None-Match", image.Header().Get("ETag")) }), 304)
	annotated := append(append([]byte{}, f.png...), 42)
	status(t, call(t, f.handler, "POST", "/api/v1/snips/"+item.ID+"/annotated", string(annotated), f.token, func(r *http.Request) { r.Header.Set("Content-Type", "application/octet-stream") }), 200)
	raw, err := os.ReadFile(filepath.Join(f.dir, "snips", "clipboard-last.png"))
	if err != nil || !bytes.Equal(raw, annotated) {
		t.Fatal("private clipboard mirror not updated", err)
	}
	status(t, call(t, f.handler, "POST", "/api/v1/snips/"+item.ID+"/copy", "", f.token, nil), 200)
	status(t, call(t, f.handler, "DELETE", "/api/v1/snips/"+item.ID, "", f.token, nil), 204)
	status(t, call(t, f.handler, "GET", "/api/v1/snips/"+item.ID+"/image", "", f.token, nil), 404)
	status(t, call(t, f.handler, "GET", "/api/v1/snips/unknown/extra", "", f.token, nil), 418)
}

func TestDaemonSnipsSourceAgentsGETViewHEADRequiresEditAndCredentialOrder(t *testing.T) {
	f := newSnipsFixture(t, "exit 1")
	viewer, token := seedAccount(t, f.boot, "private-snips-viewer", false)
	grants := f.boot.app.grants
	if err := grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/snips", "", token, nil), 200)
	status(t, call(t, f.handler, "HEAD", "/api/v1/snips", "", token, nil), 403)
	status(t, call(t, f.handler, "POST", "/api/v1/snips", "{", token, nil), 403)
	if err := grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "HEAD", "/api/v1/snips", "", token, nil), 200)
	ws, err := workspaces.New(f.boot.store).Create(context.Background(), "snips credentials", t.TempDir(), f.user)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "shell", Title: "private snips", CWD: t.TempDir(), CreatedBy: f.user, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	managed, _, err := f.tokens.IssueSessionAPIToken(context.Background(), f.user, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/snips", "", managed, nil), 200)
	status(t, call(t, f.handler, "POST", "/api/v1/snips", "{", managed, nil), 403)
	if _, err = f.boot.app.sessions.UpdateMeta(context.Background(), row.ID, json.RawMessage(`{"read_only":false}`)); err != nil {
		t.Fatal(err)
	}
	// No additional person-only rule: an RW agent with Agents Edit may upload.
	status(t, call(t, f.handler, "POST", "/api/v1/snips", string(f.png), managed, func(r *http.Request) { r.Header.Set("Content-Type", "image/png") }), 200)
	external, err := f.tokens.IssueMCPToken(context.Background(), f.user, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "POST", "/api/v1/snips", "{", external, nil), 403)
	share, _, err := f.tokens.IssueShareToken(context.Background(), f.user, row.ID, auth.Viewer, 3600, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/snips", "", share, nil), 403)
}

type snipsBlockedBody struct {
	entered, unblock, gate chan struct{}
	readOnce, closeOnce    sync.Once
	reads, closes          atomic.Int32
}

func (b *snipsBlockedBody) Read([]byte) (int, error) {
	b.reads.Add(1)
	b.readOnce.Do(func() { close(b.entered) })
	<-b.unblock
	return 0, context.Canceled
}
func (b *snipsBlockedBody) Close() error {
	b.closes.Add(1)
	b.closeOnce.Do(func() { close(b.unblock) })
	<-b.gate
	return nil
}

func TestDaemonSnipsCloseJoinsOriginalBodyAndLeavesRejectedBodiesUntouched(t *testing.T) {
	f := newSnipsFixture(t, "exit 1")
	newBody := func() *snipsBlockedBody {
		return &snipsBlockedBody{entered: make(chan struct{}), unblock: make(chan struct{}), gate: make(chan struct{})}
	}
	denied := newBody()
	request := httptest.NewRequest("POST", "/api/v1/snips", denied)
	f.handler.ServeHTTP(httptest.NewRecorder(), request)
	if denied.reads.Load() != 0 || denied.closes.Load() != 0 {
		t.Fatal("rejected body touched")
	}
	body := newBody()
	request = httptest.NewRequest("POST", "/api/v1/snips", body)
	request.Header.Set("Authorization", "Bearer "+f.token)
	done, closed := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		close(body.gate)
		t.Fatal("body not entered")
	}
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-body.unblock:
	case <-time.After(3 * time.Second):
		close(body.gate)
		t.Fatal("original body not closed")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before original Close callback")
	default:
	}
	close(body.gate)
	for _, joined := range []chan struct{}{done, closed} {
		select {
		case <-joined:
		case <-time.After(3 * time.Second):
			t.Fatal("owned handler not joined")
		}
	}
	if body.closes.Load() != 1 {
		t.Fatal("wrong original body close count", body.closes.Load())
	}
	closedBody := newBody()
	request = httptest.NewRequest("POST", "/api/v1/snips", closedBody)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, request)
	status(t, w, 503)
	if closedBody.reads.Load() != 0 || closedBody.closes.Load() != 0 {
		t.Fatal("closed admission touched body")
	}
	if err := f.boot.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed store closed", err)
	}
}

func TestDaemonSnipsCloseCancelsAndDrainsPrivateCaptureChild(t *testing.T) {
	proof := filepath.Join(t.TempDir(), "capture-pid")
	script := "echo $$ > '" + strings.ReplaceAll(proof, "'", "'\\''") + "'; exec /bin/sleep 120"
	f := newSnipsFixture(t, script)
	done := make(chan struct{})
	go func() { defer close(done); call(t, f.handler, "POST", "/api/v1/snips/capture", "", f.token, nil) }()
	var pid int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(proof)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if pid > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pid <= 0 {
		t.Fatal("private capture child not started")
	}
	f.runtime.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("capture request not joined")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatal("owned capture child still live or identity inconclusive", err)
	}
	pending, _ := filepath.Glob(filepath.Join(f.dir, "snips", "*.pending.png"))
	if len(pending) != 0 {
		t.Fatal("owned pending capture retained", pending)
	}
}

func TestDaemonSnipsMarkerRefusalBeforeEnvironmentAndStoreCreation(t *testing.T) {
	store, err := featureFixtureStore(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dir, err := ownedStateDirectory(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private marker"), 0600); err != nil {
		t.Fatal(err)
	}
	options := BootOptions{}
	options.ProviderHost.LookupEnv = func(string) (string, bool) { t.Fatal("environment evaluated before marker refusal"); return "", false }
	r, err := composeSnips(context.Background(), store, auth.New(store), authRoutePolicy{store: store, grants: access.NewGrantsRepo(store)}, options)
	if r != nil || err == nil || !strings.Contains(err.Error(), "validation-only") {
		if r != nil {
			r.Close()
		}
		t.Fatal("marked profile accepted", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "snips")); !os.IsNotExist(err) {
		t.Fatal("marked profile got media store", err)
	}
}
