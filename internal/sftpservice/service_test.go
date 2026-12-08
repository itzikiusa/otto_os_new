package sftpservice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sftpruntime"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type policyFixture struct {
	mu                sync.Mutex
	calls             []string
	deny              map[string]bool
	enforced, private bool
}

func (p *policyFixture) gate(s string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, s)
	if p.deny[s] {
		return core.Error{Kind: core.Forbidden, Detail: s}
	}
	return nil
}
func (p *policyFixture) Feature(_ context.Context, _ auth.Context, s string) error {
	return p.gate("feature:" + s)
}
func (p *policyFixture) Workspace(_ context.Context, _ auth.Context, w string, r auth.Role) error {
	return p.gate("workspace:" + w + ":" + string(r))
}
func (p *policyFixture) Enforced(context.Context, string) (bool, error) { return p.enforced, nil }
func (p *policyFixture) Authorize(_ context.Context, _ auth.Context, _ connectionsrepo.Connection, s string) error {
	return p.gate("resource:" + s)
}
func (p *policyFixture) OwnerPrivate(context.Context) (bool, error) { return p.private, nil }
func (p *policyFixture) InitializeOwner(context.Context, auth.Context, connectionsrepo.Connection, []string) error {
	return nil
}

type runnerFixture struct {
	mu    sync.Mutex
	calls []sftpruntime.Command
	fn    func(context.Context, sftpruntime.Command) (sftpruntime.Output, error)
}

func (f *runnerFixture) Run(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, c)
	}
	return sftpruntime.Output{}, nil
}

type fixture struct {
	s      *Service
	db     *state.Store
	repo   *connectionsrepo.ConnectionsRepo
	p      *policyFixture
	runner *runnerFixture
	a      auth.Context
	c      connectionsrepo.Connection
	tmp    string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	tmp := t.TempDir()
	db, e := state.Open(context.Background(), filepath.Join(tmp, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	_, e = db.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at,is_root)VALUES('root','root','fixture','2026-01-01T00:00:00Z',1),('other','other','fixture','2026-01-01T00:00:00Z',0);INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','Workspace','/tmp','2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	repo := connectionsrepo.New(db)
	ws := "w"
	c, e := repo.Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: &ws, Name: "SSH", Kind: connectionsrepo.SSH, Params: json.RawMessage(`{"host":"fixture","user":"alice"}`), CreatedBy: "root"})
	if e != nil {
		t.Fatal(e)
	}
	u := identity.User{ID: "root", IsRoot: true}
	f := &fixture{db: db, repo: repo, p: &policyFixture{deny: map[string]bool{}}, runner: &runnerFixture{}, a: auth.Context{RealUser: u, EffectiveUser: u}, c: c, tmp: tmp}
	pool := sftpruntime.NewPool(sftpruntime.PoolOptions{Session: sftpruntime.Options{TempDir: tmp, Runner: f.runner}})
	f.s, e = New(Options{Repo: repo, Policy: f.p, Pool: pool, TempDir: tmp, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := f.s.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return f
}
func req(t *testing.T, f *fixture, method, action, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1/connections/"+f.c.ID+"/sftp/"+action, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.s.ServeHTTP(w, r)
	return w
}
func TestSourceListAndMutationHTTP(t *testing.T) {
	f := setup(t)
	f.runner.fn = func(_ context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		switch string(c.Input) {
		case "pwd\n":
			return sftpruntime.Output{Stdout: []byte("Remote working directory: /home/alice\n")}, nil
		case "cd \"/home/alice\"\nls -la\n":
			return sftpruntime.Output{Stdout: []byte("-rw-r--r-- 1 a b 3 Jan 2 12:00 x\n")}, nil
		}
		return sftpruntime.Output{}, nil
	}
	w := req(t, f, "GET", "list", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"path":"/home/alice"`) || strings.Contains(w.Body.String(), `"truncated"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, v := range []struct{ action, body, batch string }{{"mkdir", `{"path":"/x"}`, "mkdir \"/x\"\n"}, {"remove", `{"path":"/x"}`, "rm \"/x\"\n"}, {"remove", `{"path":"/x","dir":true}`, "rmdir \"/x\"\n"}, {"rename", `{"from":"/x","to":"/y"}`, "rename \"/x\" \"/y\"\n"}} {
		w = req(t, f, "POST", v.action, v.body)
		if w.Code != 200 || w.Body.Len() != 0 {
			t.Fatal(v.action, w.Code, w.Body.String())
		}
		if got := string(f.runner.calls[len(f.runner.calls)-1].Input); got != v.batch {
			t.Fatal(got)
		}
	}
	w = req(t, f, "DELETE", "list", "")
	if w.Code != 405 || w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Code, w.Header())
	}
}
func TestSourceReadRootPathsAndLateAuthorization(t *testing.T) {
	f := setup(t)
	f.runner.fn = func(_ context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		batch := string(c.Input)
		if strings.HasPrefix(batch, "@ls") {
			return sftpruntime.Output{Stdout: []byte("-rw-r--r-- 1 1 1 3 Jan 2 12:00 /remote\n")}, nil
		}
		if strings.HasPrefix(batch, "get ") {
			start := strings.LastIndex(batch, " \"")
			path := strings.TrimSuffix(batch[start+2:], "\"\n")
			if e := os.WriteFile(path, []byte{0xe2, 0x82, 'x'}, 0600); e != nil {
				return sftpruntime.Output{}, e
			}
		}
		return sftpruntime.Output{}, nil
	}
	w := req(t, f, "GET", "read?path=/remote", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"text":"�x"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	_, e := f.db.Writer.Exec("UPDATE users SET is_root=0 WHERE id='root'")
	if e != nil {
		t.Fatal(e)
	}
	before := len(f.runner.calls)
	w = req(t, f, "POST", "upload", `{"local_path":"/private","remote_path":"/x"}`)
	if w.Code != 403 || len(f.runner.calls) != before || !strings.Contains(w.Body.String(), HostPathRootOnly) {
		t.Fatal(w.Code, w.Body.String())
	}
	f.p.deny["resource:sftp_read"] = true
	w = req(t, f, "GET", "list?path=/", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceExtractorAndPermissionOrder(t *testing.T) {
	f := setup(t)
	for _, q := range []string{"list?path=a&path=b", "read?path=a&path=b"} {
		w := req(t, f, "GET", q, "")
		if w.Code != 400 || !strings.Contains(w.Body.String(), "duplicate field `path`") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := req(t, f, "POST", "remove", `{"path":"a","dir":null}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req(t, f, "POST", "mkdir", `{"path":"a","path":"b"}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.p.deny["feature:edit"] = true
	w = req(t, f, "POST", "mkdir", `{`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceParamsAndHome(t *testing.T) {
	c := connectionsrepo.Connection{Kind: connectionsrepo.SSH}
	for _, raw := range []string{`{"host":"h","port":0}`, `{"host":"h","port":65536}`, `{"host":"h","port":22.0}`, `{"host":"-x"}`, `{"host":"h","jump":"x y"}`} {
		c.Params = json.RawMessage(raw)
		if _, e := ParamsFor(c); e == nil {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{`{"host":"h"}`, `{"host":"h","port":""}`, `{"host":"h","port":null}`, `{"host":"h","port":"+22"}`} {
		c.Params = json.RawMessage(raw)
		if _, e := ParamsFor(c); e != nil {
			t.Fatal(raw, e)
		}
	}
	home := "/home/alice/"
	v, e := ExpandHome("~/a/../b", &home)
	if e != nil || v != "/home/alice/a/../b" {
		t.Fatal(v, e)
	}
	if _, e = ExpandHome("~bob/x", &home); e == nil {
		t.Fatal("~user accepted")
	}
}

func TestSourcePreviewOversizeStopsAndLateAuthorizationRejects(t *testing.T) {
	f := setup(t)
	var previewLocal string
	var joined atomic.Bool
	f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		batch := string(c.Input)
		switch {
		case strings.HasPrefix(batch, "@ls "):
			return sftpruntime.Output{ExitCode: 1, Stderr: []byte("metadata unsupported")}, nil
		case strings.HasPrefix(batch, "get "):
			m := quoted.FindAllStringSubmatch(batch, -1)
			previewLocal = m[1][1]
			if e := os.WriteFile(previewLocal, bytes.Repeat([]byte{'x'}, sftpruntime.ReadCap+64), 0600); e != nil {
				return sftpruntime.Output{}, e
			}
			<-ctx.Done()
			joined.Store(true)
			return sftpruntime.Output{}, ctx.Err()
		case strings.HasPrefix(batch, "cd "):
			f.p.mu.Lock()
			f.p.deny["resource:sftp_read"] = true
			f.p.mu.Unlock()
			return sftpruntime.Output{Stdout: []byte("-rw-r--r-- 1 a b 1 Jan 2 12:00 x\n")}, nil
		}
		return sftpruntime.Output{}, nil
	}
	w := req(t, f, "GET", "read?path=/huge", "")
	var preview struct {
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	json.Unmarshal(w.Body.Bytes(), &preview)
	if w.Code != 200 || !preview.Truncated || len(preview.Text) != sftpruntime.ReadCap || !joined.Load() {
		t.Fatal(w.Code, len(preview.Text), preview.Truncated, joined.Load())
	}
	if _, e := os.Stat(previewLocal); !os.IsNotExist(e) {
		t.Fatal("preview not cleaned", e)
	}
	w = req(t, f, "GET", "list?path=/", "")
	if w.Code != 403 {
		t.Fatal("late authorization missing", w.Code, w.Body.String())
	}
}
func TestSourceActualSharedPolicyDeniesBeforeTransport(t *testing.T) {
	f := setup(t)
	f.s.o.Policy = connectionshttp.NewPolicy(f.db)
	f.a.EffectiveUser = identity.User{ID: "other"}
	w := req(t, f, "GET", "list?path=/", "")
	if w.Code != 403 || len(f.runner.calls) != 0 {
		t.Fatal(w.Code, w.Body.String(), len(f.runner.calls))
	}
}
func TestSourceServiceCloseFencesJoinsAcceptedHTTPAndJob(t *testing.T) {
	f := setup(t)
	entered := make(chan struct{})
	joined := make(chan struct{})
	f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		close(entered)
		<-ctx.Done()
		close(joined)
		return sftpruntime.Output{}, ctx.Err()
	}
	done := make(chan struct{})
	go func() { req(t, f, "GET", "list", ""); close(done) }()
	<-entered
	if e := f.s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-joined:
	default:
		t.Fatal("Close did not join runner")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not join HTTP")
	}
	f.runner.mu.Lock()
	before := len(f.runner.calls)
	f.runner.mu.Unlock()
	req(t, f, "GET", "list", "")
	f.runner.mu.Lock()
	after := len(f.runner.calls)
	f.runner.mu.Unlock()
	if before != after {
		t.Fatal("admitted after close")
	}
}
