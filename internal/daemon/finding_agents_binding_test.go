//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/findingagents"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/gitservice"
	"otto/internal/secrets"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"testing"
	"time"
)

type fixtureFindingHost struct {
	mu      sync.Mutex
	specs   []findingagents.SessionSpec
	submits chan struct{}
	block   bool
}

func (h *fixtureFindingHost) Provision(context.Context, string, string) (string, string, error) {
	return "/private/owned/fix", "before", nil
}
func (h *fixtureFindingHost) Head(context.Context, string) *string       { s := "after"; return &s }
func (h *fixtureFindingHost) TestFiles(context.Context, string) []string { return []string{} }
func (h *fixtureFindingHost) Create(_ context.Context, s findingagents.SessionSpec) *string {
	h.mu.Lock()
	h.specs = append(h.specs, s)
	h.mu.Unlock()
	id := "owned-finding-session"
	return &id
}
func (h *fixtureFindingHost) Submit(ctx context.Context, _, _ string) bool {
	select {
	case h.submits <- struct{}{}:
	default:
	}
	if h.block {
		<-ctx.Done()
		return false
	}
	return true
}
func (h *fixtureFindingHost) Verify(context.Context, string, string) (string, error) {
	return "", errors.New("fixture Cargo must not run in explicit source E2E mode")
}
func findingAgentsActualFixture(t *testing.T, h *fixtureFindingHost) (*bootFixture, string, findingmodel.Finding) {
	t.Helper()
	ctx := context.Background()
	s, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	o := privateFixtureFacts(t)
	o.apiOrigin = "http://127.0.0.1:65535"
	o.Secrets = secrets.NewFileStore(t.TempDir())
	o.findingAgentHost = h
	prior := o.ProviderHost.LookupEnv
	o.ProviderHost.LookupEnv = func(key string) (string, bool) {
		if key == "OTTO_E2E" {
			return "1", true
		}
		if prior != nil {
			return prior(key)
		}
		return "", false
	}
	o.Environment = []string{"OTTO_DEFAULT_PROVIDER= codex "}
	if o.Kubernetes == nil {
		o.Kubernetes = privateKubernetesAdapters(t, o.Home)
	}
	if o.Usage == nil {
		o.Usage = privateUsageAdapters(o.Home)
	}
	a, e := newApplication(ctx, s, o)
	if e != nil {
		s.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { a.Close(); s.Close() })
	f := &bootFixture{a, s, o}
	user, token := seedAccount(t, f, "finding-agent-root", true)
	ws, e := workspaces.New(s).Create(ctx, "Finding agents", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	repo, e := gitservice.NewStore(s).CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: ws.ID, Name: "owned", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('finding-agent-review',?,0,'2026-01-01T00:00:00Z')`, repo.ID); e != nil {
		t.Fatal(e)
	}
	item, _, e := findingsrepo.New(s).Upsert(ctx, findingsrepo.NewFinding{ReviewID: "finding-agent-review", WorkspaceID: ws.ID, RepoID: repo.ID, Title: "Source finding", Body: "body", Evidence: "proof", AgentReasoningSummary: "reason", Severity: "high", Reviewer: "review", Fingerprint: "one", RunID: "review"})
	if e != nil {
		t.Fatal(e)
	}
	return f, token, item
}
func TestIntegratedFindingAgentThreeSourceActions(t *testing.T) {
	h := &fixtureFindingHost{submits: make(chan struct{}, 4)}
	f, token, item := findingAgentsActualFixture(t, h)
	base := "/api/v1/findings/" + item.ID
	for _, action := range []string{"fix", "verify", "regression-test"} {
		status(t, call(t, f.app.handler, "POST", base+"/"+action, "", "", nil), 401)
	}
	status(t, call(t, f.app.handler, "POST", base+"/verify", "", token, nil), 400)
	w := call(t, f.app.handler, "POST", base+"/fix", "ignored body", token, nil)
	status(t, w, 200)
	var got findingmodel.FindingActionResp
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil || got.Finding.Status != findingmodel.StatusAccepted || got.SessionID == nil {
		t.Fatal(got, e)
	}
	h.mu.Lock()
	spec := h.specs[0]
	h.mu.Unlock()
	if spec.Provider != "codex" || spec.CWD != "/private/owned/fix" || spec.Action != "fix" || spec.FindingID != item.ID {
		t.Fatal(spec)
	}
	w = call(t, f.app.handler, "POST", base+"/verify", "", token, nil)
	status(t, w, 200)
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil || got.Finding.Status != findingmodel.StatusVerified || got.Note == nil || *got.Note != "e2e" {
		t.Fatal(got, e)
	}
	status(t, call(t, f.app.handler, "POST", base+"/regression-test", "", token, nil), 200)
	for _, method := range []string{"GET", "HEAD", "PUT", "BREW"} {
		w := call(t, f.app.handler, method, base+"/fix", "", token, nil)
		status(t, w, 405)
		if w.Header().Get("Allow") != "POST" {
			t.Fatal(w.Header())
		}
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/findings/%ff/fix", "", token, nil), 400)
}
func TestIntegratedFindingAgentCloseJoinsAcceptedSubmitAndRetainsStore(t *testing.T) {
	h := &fixtureFindingHost{submits: make(chan struct{}, 1), block: true}
	f, token, item := findingAgentsActualFixture(t, h)
	status(t, call(t, f.app.handler, "POST", "/api/v1/findings/"+item.ID+"/fix", "", token, nil), 200)
	select {
	case <-h.submits:
	case <-time.After(time.Second):
		t.Fatal("source submit not started")
	}
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("finding submit owner did not join")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/findings/"+item.ID+"/fix", "", token, nil), 503)
}

func TestIntegratedFindingAgentSourceAdmissionBeforeMethodAndDecode(t *testing.T) {
	h := &fixtureFindingHost{submits: make(chan struct{}, 1)}
	f, root, _ := findingAgentsActualFixture(t, h)
	ctx := context.Background()
	path := "/api/v1/findings/%ff/fix"
	user, token := seedAccount(t, f, "finding-agent-viewer", false)
	if err := f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Git, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 405)
	status(t, call(t, f.app.handler, "HEAD", path, "", token, nil), 403)
	status(t, call(t, f.app.handler, "POST", path, "", token, nil), 403)
	if err := f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "PUT", path, "", token, nil), 405)
	status(t, call(t, f.app.handler, "POST", path, "", token, nil), 400)
	actor, err := auth.New(f.store).Authenticate(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		actor   auth.Context
		message string
	}{
		{func() auth.Context { a := actor; a.MCPOnly = true; return a }(), "mcp-restricted"},
		{func() auth.Context { a := actor; sid := "missing"; a.ManagedSessionID = &sid; return a }(), "read-only"},
		{func() auth.Context {
			a := actor
			a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
			return a
		}(), "email-OTP"},
		{func() auth.Context { a := actor; a.Scope = &auth.SessionScope{SessionID: "private"}; return a }(), "single session"},
	} {
		body := newUsageStalledBody()
		req := httptest.NewRequest("PUT", path, nil)
		req.Host = "localhost"
		req.RemoteAddr = "127.0.0.1:1234"
		req.Body = body
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, tc.actor))
		w := httptest.NewRecorder()
		f.app.handler.ServeHTTP(w, req)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.message) {
			t.Fatal(w.Code, w.Body.String())
		}
		usageBodyUntouched(t, body)
		body.Close()
	}
}
