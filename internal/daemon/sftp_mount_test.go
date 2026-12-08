package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/sftpruntime"
	"otto/internal/sftpservice"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type sftpAppRunner struct {
	mu    sync.Mutex
	calls []sftpruntime.Command
	fn    func(context.Context, sftpruntime.Command) (sftpruntime.Output, error)
}

func (s *sftpAppRunner) Run(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
	s.mu.Lock()
	s.calls = append(s.calls, c)
	fn := s.fn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, c)
	}
	if string(c.Input) == "pwd\n" {
		return sftpruntime.Output{Stdout: []byte("Remote working directory: /remote\n")}, nil
	}
	if strings.Contains(string(c.Input), "ls -la") {
		return sftpruntime.Output{Stdout: []byte("-rw-r--r-- 1 a b 3 Jan 2 12:00 report * literal.txt\n")}, nil
	}
	return sftpruntime.Output{}, nil
}
func (s *sftpAppRunner) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.calls) }
func sftpAppFixture(t *testing.T) (*bootFixture, *sftpAppRunner, identity.User, string, connectionsrepo.Connection) {
	t.Helper()
	ctx := context.Background()
	store, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	runner := &sftpAppRunner{}
	o := privateFixtureBootOptions(t)
	o.apiOrigin = "http://127.0.0.1:65535"
	o.SFTPPool = sftpruntime.NewPool(sftpruntime.PoolOptions{Session: sftpruntime.Options{TempDir: t.TempDir(), Runner: runner, Lifecycle: context.Background()}})
	app, e := newApplication(ctx, store, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(app.Close)
	f := &bootFixture{app: app, store: store, options: o}
	u, token := seedAccount(t, f, "sftp-root", true)
	conn, e := connectionsrepo.New(store).Create(ctx, connectionsrepo.NewConnection{Name: "private SFTP", Kind: connectionsrepo.SSH, Params: json.RawMessage(`{"host":"controlled.invalid"}`), CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	if runner.count() != 0 {
		t.Fatal("construction ran transport")
	}
	return f, runner, u, token, conn
}
func TestIntegratedSFTPProtectedMount(t *testing.T) {
	f, runner, _, token, c := sftpAppFixture(t)
	_, denied := seedAccount(t, f, "sftp-denied", false)
	base := "/api/v1/connections/" + c.ID + "/sftp/"
	paths := []struct{ method, path string }{{"GET", "list"}, {"GET", "read"}, {"POST", "download"}, {"POST", "upload"}, {"POST", "mkdir"}, {"POST", "remove"}, {"POST", "rename"}, {"GET", "transfers"}, {"POST", "transfers"}, {"POST", "transfers/missing/cancel"}}
	for _, p := range paths {
		status(t, call(t, f.app.handler, p.method, base+p.path, "{}", "", nil), 401)
		status(t, call(t, f.app.handler, p.method, base+p.path, "{}", denied, nil), 403)
	}
	status(t, call(t, f.app.handler, "DELETE", base+"list", "", "", nil), 401)
	status(t, call(t, f.app.handler, "DELETE", base+"list", "", denied, nil), 403)
	w := call(t, f.app.handler, "DELETE", base+"list", "", token, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Header())
	}
	if runner.count() != 0 {
		t.Fatal("denials or fallback reached transport")
	}
	w = call(t, f.app.handler, "GET", base+"list", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"path":"/remote"`) || !strings.Contains(w.Body.String(), "report * literal.txt") {
		t.Fatal(w.Body.String())
	}
	for _, p := range []struct{ path, body string }{{"mkdir", `{"path":"/private folder"}`}, {"remove", `{"path":"/private folder","dir":true}`}, {"rename", `{"from":"/a","to":"/b"}`}} {
		status(t, call(t, f.app.handler, "POST", base+p.path, p.body, token, nil), 200)
	}
	status(t, call(t, f.app.handler, "GET", base+"transfers", "", token, nil), 200)
	w = call(t, f.app.handler, "HEAD", base+"list?path=a&path=b", "", token, nil)
	status(t, w, 400)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD extraction body", w.Body.String())
	}
	if f.app.sftp == nil || f.app.sftp.repo.Pool() != f.store {
		t.Fatal("SFTP is not on the actual Store")
	}
}
func TestIntegratedSFTPManagedReadOnlyAndViewerTransferGate(t *testing.T) {
	f, runner, u, token, c := sftpAppFixture(t)
	ctx := context.Background()
	base := "/api/v1/connections/" + c.ID + "/sftp/"
	ws, e := workspaces.New(f.store).Create(ctx, "SFTP private", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "private-unlaunched", Title: "readonly", CWD: ws.RootPath, CreatedBy: u.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(ctx, u.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "POST", base+"mkdir", "{", managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Body.String())
	}
	mcp, e := auth.New(f.store).IssueMCPToken(ctx, u.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "POST", base+"mkdir", "{", mcp, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", base+"mkdir", "{", token, nil), 400)
	status(t, call(t, f.app.handler, "POST", base+"mkdir", "{}", token, nil), 422)
	viewer, viewerToken := seedAccount(t, f, "sftp-viewer", false)
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE connections SET workspace_id=? WHERE id=?`, ws.ID, c.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,'viewer')`, ws.ID, viewer.ID); e != nil {
		t.Fatal(e)
	}

	legacyRepo := access.NewResourceAccessRepo(f.store)
	legacy, e := legacyRepo.GetPolicy(ctx, access.Connection, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	legacy.Mode = access.Legacy
	if _, e = legacyRepo.PutPolicy(ctx, legacy, legacy.Revision, access.AccessActor{RealUserID: u.ID}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base+"list?path=/remote", "", viewerToken, nil), 200)
	before := runner.count()
	status(t, call(t, f.app.handler, "GET", base+"transfers", "", viewerToken, nil), 403)
	if runner.count() != before {
		t.Fatal("transfer list gate reached transport")
	}
}
func TestIntegratedSFTPResourceRevocationBeforeReadPublication(t *testing.T) {
	f, runner, owner, _, c := sftpAppFixture(t)
	ctx := context.Background()
	u, token := seedAccount(t, f, "sftp-resource-reader", false)
	if e := access.NewGrantsRepo(f.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(f.store)
	p, e := repo.GetPolicy(ctx, access.Connection, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	p.Mode = access.Enforced
	p.Rules = []access.AccessRule{{ID: "allow", SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Allow, Operations: []string{"discover", "sftp_read"}}}
	p, e = repo.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		if strings.Contains(string(c.Input), "ls -la") {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return sftpruntime.Output{}, ctx.Err()
			}
			return sftpruntime.Output{Stdout: []byte("-rw-r--r-- 1 a b 3 Jan 2 12:00 private.txt\n")}, nil
		}
		return sftpruntime.Output{}, nil
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- call(t, f.app.handler, "GET", "/api/v1/connections/"+c.ID+"/sftp/list?path=/remote", "", token, nil)
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("controlled listing not entered")
	}
	p.Rules = append(p.Rules, access.AccessRule{ID: "deny", SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Deny, Operations: []string{"sftp_read"}})
	if _, e = repo.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: owner.ID}); e != nil {
		t.Fatal(e)
	}
	once.Do(func() { close(release) })
	select {
	case w := <-done:
		status(t, w, 403)
		if strings.Contains(w.Body.String(), "private.txt") {
			t.Fatal("revoked listing published")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request not joined")
	}
}

type sftpAppBlockingBody struct {
	entered, closed chan struct{}
	enter, close    sync.Once
}

func (b *sftpAppBlockingBody) Read([]byte) (int, error) {
	b.enter.Do(func() { close(b.entered) })
	<-b.closed
	return 0, errors.New("private body closed")
}
func (b *sftpAppBlockingBody) Close() error { b.close.Do(func() { close(b.closed) }); return nil }
func TestIntegratedSFTPCloseJoinsAcceptedBodyAndPool(t *testing.T) {
	f, runner, _, token, c := sftpAppFixture(t)
	body := &sftpAppBlockingBody{entered: make(chan struct{}), closed: make(chan struct{})}
	defer body.Close()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/connections/"+c.ID+"/sftp/mkdir", body)
	r.Host = "localhost"
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("body not admitted")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("app close did not join")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request outlived close")
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/connections/"+c.ID+"/sftp/list", "", token, nil), 503)
	if runner.count() != 0 {
		t.Fatal("body-only request orclose started transport")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}
func TestIntegratedSFTPRevokedConnectionSelfCancellation(t *testing.T) {
	f, runner, _, token, c := sftpAppFixture(t)
	local := filepath.Join(t.TempDir(), "upload.txt")
	if e := os.WriteFile(local, []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	entered, stopped := make(chan struct{}), make(chan struct{})
	runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		if strings.HasPrefix(string(c.Input), "put ") {
			close(entered)
			<-ctx.Done()
			close(stopped)
			return sftpruntime.Output{}, ctx.Err()
		}
		return sftpruntime.Output{}, nil
	}
	raw, _ := json.Marshal(map[string]any{"direction": "upload", "local_path": local, "remote_path": "/private/upload.txt", "timeout_secs": 10})
	base := "/api/v1/connections/" + c.ID + "/sftp/"
	w := call(t, f.app.handler, "POST", base+"transfers", string(raw), token, nil)
	status(t, w, 202)
	var transfer sftpservice.Transfer
	if e := json.Unmarshal(w.Body.Bytes(), &transfer); e != nil || transfer.ID == "" {
		t.Fatal(w.Body.String(), e)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("controlled transfer not entered")
	}
	if e := connectionsrepo.New(f.store).Delete(context.Background(), c.ID); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", base+"transfers/"+transfer.ID+"/cancel", "", token, nil), 204)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not interrupt transfer")
	}
	f.app.Close()
	before := runner.count()
	status(t, call(t, f.app.handler, "POST", base+"mkdir", `{"path":"/late"}`, token, nil), 503)
	if runner.count() != before {
		t.Fatal("transport after appclose")
	}
}

func TestIntegratedSFTPSourcePathExtraction(t *testing.T) {
	f, runner, _, token, c := sftpAppFixture(t)
	w := call(t, f.app.handler, "GET", "/api/v1/connections/%ff/sftp/list?path=/remote", "", token, nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "Invalid UTF-8 in `id`") {
		t.Fatal(w.Body.String())
	}
	if runner.count() != 0 {
		t.Fatal("invalid UTF8 reached transport")
	}
	w = call(t, f.app.handler, "POST", "/api/v1/connections/"+c.ID+"/sftp/transfers/%ff/cancel", "", token, nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "Invalid UTF-8 in `transfer_id`") {
		t.Fatal(w.Body.String())
	}
	if _, e := f.store.Writer.Exec(`UPDATE connections SET id='literal/id' WHERE id=?`, c.ID); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/connections/literal%2Fid/sftp/list?path=/remote", "", token, nil), 200)
}

func TestIntegratedSFTPSourceFeatureDenial(t *testing.T) {
	f, runner, _, _, c := sftpAppFixture(t)
	_, token := seedAccount(t, f, "sftp-no-page-message", false)
	w := call(t, f.app.handler, "GET", "/api/v1/connections/"+c.ID+"/sftp/list", "", token, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "requires connections:view") {
		t.Fatal("source outer feature diagnostic", w.Body.String())
	}
	if runner.count() != 0 {
		t.Fatal("feature denial reached Runner")
	}
}
