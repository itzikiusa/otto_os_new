package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/memory"
	"otto/internal/proof"
	"otto/internal/proofhttp"
	"otto/internal/secrets"
	"otto/internal/workspaces"
)

type proofHostFixture struct {
	*notificationHostFixture
	policy    authRoutePolicy
	secret    *secrets.FileStore
	memory    *memoryRuntime
	workspace string
}

func newProofHostFixture(t *testing.T) *proofHostFixture {
	t.Helper()
	base := newNotificationHostFixture(t)
	f := &proofHostFixture{notificationHostFixture: base, policy: authRoutePolicy{store: base.store, grants: access.NewGrantsRepo(base.store)}, secret: secrets.NewFileStore(t.TempDir())}
	actor, err := base.tokens.Authenticate(context.Background(), base.token)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(base.store).Create(context.Background(), "Proof fixture", t.TempDir(), actor.EffectiveUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.workspace = ws.ID
	f.memory, err = composeMemory(context.Background(), base.store, BootOptions{Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.memory.Close() })
	return f
}
func (f *proofHostFixture) compose(t *testing.T) *proofRuntime {
	t.Helper()
	r, err := composeProof(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secret, f.memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}
func (f *proofHostFixture) call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, f.request(method, path, body))
	return w
}
func (f *proofHostFixture) create(t *testing.T, h http.Handler) proof.Pack {
	t.Helper()
	w := f.call(h, "POST", "/api/v1/workspaces/"+f.workspace+"/proof-packs", `{"work_item_kind":"manual","work_item_id":"owned","title":"Actual proof"}`)
	var p proof.Pack
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.ID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	return p
}

func TestProofHostActualSharedMemoryServiceStoreEventsMediaAndDispatch(t *testing.T) {
	f := newProofHostFixture(t)
	r := f.compose(t)
	if r.memory != f.memory || r.service == nil || !r.service.UsesStore(f.store) || r.prHost != r.service || r.service.Repository().MediaDir() != filepath.Join(f.dir, "proof-media") {
		t.Fatal("actual dependencies or source profile path replaced")
	}
	h := dispatchProof(http.NotFoundHandler(), r)
	if w := f.call(h, "HEAD", "/api/v1/workspaces/"+f.workspace+"/proof-packs?limit=not-a-number", ""); w.Code != 400 || w.Body.Len() != 0 {
		t.Fatal("implicit HEAD leaked query rejection body", w.Code, w.Body.String())
	}
	if w := call(t, h, "GET", "/api/v1/workspaces/"+f.workspace+"/proof-packs", "", "", nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	for _, path := range []string{"/api/v1/proof-packs/admin/import", "/api/v1/proof-packs/absent/unknown", "/api/v1/library/proof", "/api/v1/memory"} {
		if w := f.call(h, "GET", path, ""); w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	p := f.create(t, h)
	base := "/api/v1/proof-packs/" + p.ID
	sub := f.bus.Subscribe()
	defer sub.Close()
	w := f.call(h, "POST", base+"/artifacts", `{"kind":"approval","title":"Actual approval","content":"private evidence","status":"passed"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	event, err := sub.TryRecv()
	if _, ok := event.(events.ProofPackUpdated); err != nil || !ok {
		t.Fatal(event, err)
	}
	w = f.call(h, "GET", base, "")
	var detail proofhttp.DetailResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || len(detail.Artifacts) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	data := []byte("owned-media")
	request := httptest.NewRequest("POST", base+"/media?title=owned.png", bytes.NewReader(data))
	request.Header.Set("Authorization", "Bearer "+f.token)
	request.Header.Set("Content-Type", "image/png")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	sha := proof.BytesSHA256(data)
	path := filepath.Join(f.dir, "proof-media", sha[:2], sha)
	stored, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatal("media escaped owned source path", path, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	in := memory.DefaultNewMemory()
	in.Scope = memory.Workspace
	in.Body = "memory outlives proof"
	if rows, err := f.memory.service.Save(context.Background(), f.workspace, "u", []memory.NewMemory{in}); err != nil || len(rows) != 1 {
		t.Fatal("proof closed borrowed Memory", rows, err)
	}
	if err := f.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed Store closed", err)
	}
}

func TestProofHostLegacyExportUsesSameActualMemory(t *testing.T) {
	f := newProofHostFixture(t)
	r := f.compose(t)
	ctx := context.Background()
	for _, query := range []string{`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('proof-repo',?,'private','/owned/repo','2026-10-01T00:00:00Z')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('proof-review','proof-repo',7,'2026-10-01T00:00:00Z')`} {
		var err error
		if strings.Contains(query, "VALUES('proof-repo'") {
			_, err = f.store.Writer.Exec(query, f.workspace)
		} else {
			_, err = f.store.Writer.Exec(query)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	findings := findingsrepo.New(f.store)
	finding, _, err := findings.Upsert(ctx, findingsrepo.NewFinding{ReviewID: "proof-review", WorkspaceID: f.workspace, RepoID: "proof-repo", Severity: "high", Fingerprint: "proof-owned", Title: "Owned verified issue", Body: "synthetic body", Evidence: "owned evidence", AgentReasoningSummary: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []findingmodel.FindingStatus{findingmodel.StatusAccepted, findingmodel.StatusVerified} {
		if _, err := findings.SetStatus(ctx, finding.ID, state, "u"); err != nil {
			t.Fatal(err)
		}
	}
	w := f.call(r, "POST", "/api/v1/reviews/proof-review/proof-pack/export", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rows, err := f.memory.service.List(ctx, f.workspace, memory.ListFilter{})
	if err != nil || len(rows) != 1 || rows[0].Kind != "finding" || !strings.Contains(rows[0].Body, "synthetic body") {
		t.Fatal("legacy export bypassed actual shared Memory", rows, err)
	}
}

func TestProofHostAuthCredentialPrecedenceAndExactFeatureRungs(t *testing.T) {
	f := newProofHostFixture(t)
	r := f.compose(t)
	actor, err := f.tokens.Authenticate(context.Background(), f.token)
	if err != nil {
		t.Fatal(err)
	}
	actorCall := func(a auth.Context, method, path, body string) *httptest.ResponseRecorder {
		req := f.request(method, path, body)
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, a))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	path := "/api/v1/workspaces/" + f.workspace + "/proof-packs"
	sid := "absent-agent"
	actor.ManagedSessionID = &sid
	actor.Scope = &auth.SessionScope{SessionID: "s", OTPPending: true}
	actor.MCPOnly = true
	w := actorCall(actor, "POST", path, "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Code, w.Body.String())
	}
	actor.MCPOnly = false
	w = actorCall(actor, "POST", path, "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Code, w.Body.String())
	}
	actor.ManagedSessionID = nil
	w = actorCall(actor, "POST", path, "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "email-OTP") {
		t.Fatal(w.Code, w.Body.String())
	}
	viewer, err := identity.New(f.store).Create(context.Background(), "proof-viewer", "synthetic", "Viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	actor = auth.Context{EffectiveUser: viewer}
	if _, err := f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'viewer')`, f.workspace, viewer.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.ProofPack, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", path, 200}, {"HEAD", path, 403}, {"HEAD", "/api/v1/workspaces/" + f.workspace + "/proof-summary", 200}, {"POST", path + "/archive-sessions", 403}, {"GET", "/api/v1/reviews/missing/proof-pack", 403}} {
		w = actorCall(actor, tc.method, tc.path, "")
		if w.Code != tc.want || (tc.method == "HEAD" && w.Body.Len() != 0) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
}

func TestProofHostCloseInterruptsAcceptedBodyAndBorrowsMemory(t *testing.T) {
	f := newProofHostFixture(t)
	r := f.compose(t)
	body := newUsageStalledBody()
	defer body.Close()
	req := f.request("POST", "/api/v1/workspaces/"+f.workspace+"/proof-packs", "")
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("did not enter body")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		body.Close()
		t.Fatal("close did not interrupt/join accepted body")
	}
	select {
	case <-done:
	default:
		t.Fatal("handler escaped shutdown join")
	}
	w := f.call(r, "GET", "/api/v1/workspaces/"+f.workspace+"/proof-packs", "")
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	if err := f.store.Reader.Ping(); err != nil {
		t.Fatal(err)
	}
}

func TestProofHostRejectsMissingOrMixedOwnershipAndValidationProfile(t *testing.T) {
	f := newProofHostFixture(t)
	other := newNotificationHostFixture(t)
	t.Run("foreign auth", func(t *testing.T) {
		if r, err := composeProof(context.Background(), f.store, other.tokens, f.policy, f.bus, f.secret, f.memory); err == nil || r != nil {
			if r != nil {
				r.Close()
			}
			t.Fatal("foreign auth repository accepted for actual owned Store", err)
		}
	})
	t.Run("foreign grants", func(t *testing.T) {
		if r, err := composeProof(context.Background(), f.store, f.tokens, authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(other.store)}, f.bus, f.secret, f.memory); err == nil || r != nil {
			if r != nil {
				r.Close()
			}
			t.Fatal("foreign grants repository accepted for actual owned Store", err)
		}
	})
	if r, err := composeProof(context.Background(), other.store, f.tokens, authRoutePolicy{store: other.store, grants: access.NewGrantsRepo(other.store)}, f.bus, f.secret, f.memory); err == nil || r != nil {
		t.Fatal("mixed Memory/Proof authority accepted", err)
	}
	if r, err := composeProof(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secret, nil); err == nil || r != nil {
		t.Fatal("nil Memory owner accepted", err)
	}
	var noSecrets *secrets.FileStore
	if r, err := composeProof(context.Background(), f.store, f.tokens, f.policy, f.bus, noSecrets, f.memory); err == nil || r != nil {
		t.Fatal("typed nil SecretStore accepted", err)
	}
	if r, err := composeProof(nil, f.store, f.tokens, f.policy, f.bus, f.secret, f.memory); err == nil || r != nil {
		t.Fatal("nil lifetime accepted", err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := composeProof(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secret, f.memory); err == nil || r != nil {
		t.Fatal("validation profile activated Proof", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "proof-media")); !os.IsNotExist(err) {
		t.Fatal("media activated before validation refusal", err)
	}
}
