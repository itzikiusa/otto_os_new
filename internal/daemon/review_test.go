package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/meta"
	"otto/internal/review"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
)

type reviewHostFixture struct {
	*usageHostFixture
	owner     *reviewRuntime
	options   reviewHostOptions
	providers *meta.Registry
}

func newReviewHostFixture(t *testing.T) *reviewHostFixture {
	t.Helper()
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager.ShutdownAll(context.Background())
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	usage := f.compose(t)
	memory, e := composeMemory(f.ctx, f.store, BootOptions{Environment: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { memory.Close() })
	secret := secrets.NewFileStore(t.TempDir())
	proof, e := composeProof(f.ctx, f.store, f.tokens, f.policy, f.bus, secret, memory)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { proof.Close() })
	issues, e := composeIssues(f.ctx, f.store, f.tokens, f.policy, BootOptions{Secrets: secret})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(issues.Close)
	orchestrator, e := composeOrchestrator(f.ctx, BootOptions{Home: func() (string, bool) { return f.opts.Home, true }, ProviderHost: meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "CLAUDE_BIN" {
			return filepath.Join(f.opts.Home, "must-not-exist"), true
		}
		return "", false
	}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(orchestrator.Close)
	// These actual borrowed services are the same fields supplied by the real DB
	// owner. No SQL engine or new runner is constructed by Review.
	turns := agentrun.NewService(f.manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	database := &databaseRuntime{assistant: &databaseAssistantRuntime{turns: turns}, orchestrator: orchestrator}
	options := reviewHostOptions{Home: f.opts.Home, Library: contextengine.NewLibrary(t.TempDir()), Git: newTestDaemonGitStore(f.store), GitOptions: newTestDaemonGitOptions(filepath.Join(f.opts.Home, "git-must-not-exist"), nil), Database: database, Proof: proof, Issues: issues, Usage: usage, Secrets: secret}
	owner, e := composeReview(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { owner.Close() })
	return &reviewHostFixture{f, owner, options, providers}
}
func TestReviewHostConcreteRoutesBorrowedAuthorityAndDecisions(t *testing.T) {
	f := newReviewHostFixture(t)
	ctx := context.Background()
	h := dispatchReview(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), f.owner)
	if len(review.HTTPBindings()) != 28 {
		t.Fatal("source28", review.HTTPBindings())
	}
	for _, b := range review.HTTPBindings() {
		w := usageHostRequest(h, b.Method, b.Pattern, "", "")
		if w.Code != 401 {
			t.Fatalf("%s %s: %d %s", b.Method, b.Pattern, w.Code, w.Body.String())
		}
	}
	if w := usageHostRequest(h, "GET", "/api/v1/not-review", "", f.token); w.Code != 418 {
		t.Fatal(w.Code)
	}
	for _, method := range []string{"GET", "HEAD"} {
		w := usageHostRequest(h, method, "/api/v1/settings/pr-review", "", f.token)
		if w.Code != 200 || method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	_, e := f.store.Writer.ExecContext(ctx, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('review-owned',?,'Private',?,'2026-01-01T00:00:00Z')`, f.session.WorkspaceID, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	row, e := f.owner.repo.CreateReview(ctx, "review-owned", 0)
	if e != nil {
		t.Fatal(e)
	}
	c, e := f.owner.repo.AddComment(ctx, row.ID, nil, nil, review.CommentBug, "private observation")
	if e != nil {
		t.Fatal(e)
	}
	for _, action := range []string{"approve", "decline"} {
		w := usageHostRequest(h, "POST", "/api/v1/pr-review-comments/"+c.ID+"/"+action, "not JSON", f.token)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	got, e := f.owner.repo.GetComment(ctx, c.ID)
	if e != nil || got.State != review.CommentDeclined || got.Posted {
		t.Fatal(got, e)
	}
	if e = f.owner.Close(); e != nil {
		t.Fatal(e)
	}
	if w := usageHostRequest(h, "GET", "/api/v1/settings/pr-review", "", f.token); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if !f.options.Proof.memory.available(f.store) {
		t.Fatal("Review closed borrowed Memory")
	}
	var n int
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM pr_review_comments`).Scan(&n); e != nil || n != 1 {
		t.Fatal(n, e)
	}
}
func TestReviewHostSourceCredentialClassesBeforeReadonlyAndScope(t *testing.T) {
	f := newReviewHostFixture(t)
	ctx := context.Background()
	managed, _, e := f.tokens.IssueSessionAPIToken(ctx, f.ownerID(), f.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.store.Writer.ExecContext(ctx, `UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, f.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ path, want string }{
		{"/api/v1/settings/pr-review", "cannot administer Otto"},
		{"/api/v1/settings/pr-review/presets", "cannot administer Otto"},
		{"/api/v1/pr-review-comments/missing/approve", "cannot administer Otto"},
		{"/api/v1/pr-review-comments/missing/decline", "read-only"},
	} {
		method := "POST"
		if strings.HasPrefix(tc.path, "/api/v1/settings/") {
			method = "PUT"
		}
		w := usageHostRequest(f.owner, method, tc.path, "{invalid", managed)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
}
func (f *reviewHostFixture) ownerID() string { return f.usageHostFixture.owner.ID }
func TestReviewHostCloseInterruptsAcceptedBodyAndResponse(t *testing.T) {
	t.Run("body", func(t *testing.T) {
		f := newReviewHostFixture(t)
		body := newIssuesReviewBody()
		defer body.Close()
		req := httptest.NewRequest("PUT", "/api/v1/settings/pr-review", nil)
		req.Body = body
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.token)
		done := make(chan struct{})
		go func() { defer close(done); f.owner.ServeHTTP(httptest.NewRecorder(), req) }()
		select {
		case <-body.entered:
		case <-time.After(time.Second):
			t.Fatal("actual typed body not entered")
		}
		closed := make(chan error, 1)
		go func() { closed <- f.owner.Close() }()
		select {
		case e := <-closed:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(250 * time.Millisecond):
			body.Close()
			<-closed
			t.Fatal("Close did not interrupt accepted Body.Read")
		}
		<-done
	})
	t.Run("response", func(t *testing.T) {
		f := newReviewHostFixture(t)
		w := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
		req := httptest.NewRequest("GET", "/api/v1/settings/pr-review", nil)
		req.Header.Set("Authorization", "Bearer "+f.token)
		done := make(chan struct{})
		go func() { defer close(done); f.owner.ServeHTTP(w, req) }()
		defer func() { w.SetWriteDeadline(time.Now()); <-done }()
		select {
		case <-w.entered:
		case <-time.After(time.Second):
			t.Fatal("actual config response not entered")
		}
		closed := make(chan error, 1)
		go func() { closed <- f.owner.Close() }()
		select {
		case e := <-closed:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(250 * time.Millisecond):
			w.SetWriteDeadline(time.Now())
			<-closed
			t.Fatal("Close did not interrupt admitted response write")
		}
	})
}
func TestReviewHostRejectsUnavailableOrForeignAuthorityBeforeWork(t *testing.T) {
	f := newReviewHostFixture(t)
	for _, change := range []func(*reviewHostOptions){func(o *reviewHostOptions) { o.Database = nil }, func(o *reviewHostOptions) { o.Proof = nil }, func(o *reviewHostOptions) { o.Usage = nil }, func(o *reviewHostOptions) { o.Issues = nil }, func(o *reviewHostOptions) { o.Library = nil }, func(o *reviewHostOptions) { o.Secrets = nil }, func(o *reviewHostOptions) { o.Home = "relative" }} {
		o := f.options
		change(&o)
		r, e := composeReview(f.ctx, f.store, f.tokens, f.policy, f.manager, f.providers, f.bus, o)
		if e == nil || r != nil {
			t.Fatal("missing actual authority accepted")
		}
	}
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if r, e := composeReview(ctx, f.store, f.tokens, f.policy, f.manager, f.providers, f.bus, f.options); !errors.Is(e, context.Canceled) || r != nil {
		t.Fatal(r, e)
	}
}

func TestReviewHostRejectedBodiesRemainUntouched(t *testing.T) {
	f := newReviewHostFixture(t)
	body := newIssuesReviewBody()
	defer body.Close()
	req := httptest.NewRequest("PUT", "/api/v1/settings/pr-review", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	w := httptest.NewRecorder()
	f.owner.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := f.owner.Close(); e != nil {
		t.Fatal(e)
	}
	assertIssuesReviewBodyUntouched(t, body)
}
