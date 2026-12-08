package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newImproveHostFixture(t *testing.T) (*reviewHostFixture, *improveRuntime) {
	t.Helper()
	f := newReviewHostFixture(t)
	owner, err := composeImprove(f.ctx, f.store, f.tokens, f.policy, f.bus, f.owner, transcript.RootsEnv{Isolated: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { owner.Close() })
	return f, owner
}
func TestImproveHostActualSharedFeedbackRoutesAndInertConstruction(t *testing.T) {
	f, r := newImproveHostFixture(t)
	if r.engine.FeedbackService != f.owner.feedback || !r.engine.UsesStore(f.store) || !r.engine.UsesEvents(f.bus) || r.scheduler != nil || r.live != nil {
		t.Fatal("not actual shared inert authority")
	}
	h := dispatchImprove(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	if len(improve.HTTPBindings()) != 10 {
		t.Fatal(improve.HTTPBindings())
	}
	for _, route := range improve.HTTPBindings() {
		w := usageHostRequest(h, route.Method, route.Pattern, "", "")
		if w.Code != 401 {
			t.Fatal(route, w.Code, w.Body.String())
		}
	}
	path := "/api/v1/workspaces/" + f.session.WorkspaceID + "/self-improvement"
	if w := usageHostRequest(h, "GET", path, "", f.token); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := usageHostRequest(h, "HEAD", path, "", f.token); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := usageHostRequest(h, "GET", "/api/v1/not-improvement", "", f.token); w.Code != 418 {
		t.Fatal(w.Code)
	}
	if err := r.StartBackground(); err != nil {
		t.Fatal(err)
	}
	scheduler, live := r.scheduler, r.live
	if scheduler == nil || live == nil {
		t.Fatal("source handles not retained")
	}
	if err := r.StartBackground(); err != nil || scheduler != r.scheduler || live != r.live {
		t.Fatal("duplicate background activation", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.StartBackground(); err == nil {
		t.Fatal("activation after close")
	}
	if w := usageHostRequest(f.owner, "GET", "/api/v1/settings/pr-review", "", f.token); w.Code != 200 {
		t.Fatal("closed borrowed Review", w.Code, w.Body.String())
	}
	if err := f.store.Reader.Ping(); err != nil {
		t.Fatal("closed borrowed Store", err)
	}
}
func TestImproveHostExactCredentialsBeforeBodies(t *testing.T) {
	f, r := newImproveHostFixture(t)
	ctx := context.Background()
	share, _, err := f.tokens.IssueShareToken(ctx, f.ownerID(), f.session.ID, auth.Viewer, 3600, nil)
	if err != nil {
		t.Fatal(err)
	}
	otp, _, _, err := f.tokens.IssueShareOTPToken(ctx, f.ownerID(), f.session.ID, auth.Viewer, 3600, nil, "private@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	mcp, err := f.tokens.IssueMCPToken(ctx, f.ownerID(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, credential := range []struct{ name, token string }{{"share", share}, {"otp", otp}, {"mcp", mcp}} {
		for _, route := range improve.HTTPBindings() {
			body := &independentReviewUntouchedBody{}
			req := httptest.NewRequest(route.Method, route.Pattern, nil)
			req.Body = body
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+credential.token)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			want := "share token is scoped"
			if credential.name == "otp" {
				want = "share requires email-OTP"
			}
			admin := route.Method == "PUT" || strings.HasPrefix(route.Pattern, "/api/v1/improvement/edits/")
			if admin {
				want = "cannot administer Otto"
			}
			if credential.name == "mcp" {
				want = "mcp-restricted token"
			}
			if w.Code != 403 || !strings.Contains(w.Body.String(), want) || body.read != 0 || body.closed != 0 {
				t.Fatal(credential.name, route, w.Code, w.Body.String(), body.read, body.closed)
			}
		}
	}
	managed, _, err := f.tokens.IssueSessionAPIToken(ctx, f.ownerID(), f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, f.session.ID); err != nil {
		t.Fatal(err)
	}
	for _, route := range improve.HTTPBindings() {
		if route.Method == "GET" {
			continue
		}
		want := "read-only"
		if route.Method == "PUT" || strings.HasPrefix(route.Pattern, "/api/v1/improvement/edits/") {
			want = "cannot administer Otto"
		}
		w := usageHostRequest(r, route.Method, route.Pattern, "{invalid", managed)
		if w.Code != 403 || !strings.Contains(w.Body.String(), want) {
			t.Fatal(route, w.Code, w.Body.String())
		}
	}
}
func TestImproveHostCloseInterruptsOriginalBodyAndResponse(t *testing.T) {
	t.Run("body", func(t *testing.T) {
		f, r := newImproveHostFixture(t)
		body := newIssuesReviewBody()
		defer body.Close()
		req := httptest.NewRequest("PUT", "/api/v1/workspaces/"+f.session.WorkspaceID+"/self-improvement", nil)
		req.Body = body
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.token)
		done := make(chan struct{})
		go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), req) }()
		select {
		case <-body.entered:
		case <-time.After(time.Second):
			t.Fatal("actual body never entered")
		}
		closed := make(chan error, 1)
		go func() { closed <- r.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(250 * time.Millisecond):
			body.Close()
			<-closed
			t.Fatal("Close did not interrupt/join original Body.Read")
		}
		<-done
	})
	t.Run("response", func(t *testing.T) {
		f, r := newImproveHostFixture(t)
		w := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
		req := httptest.NewRequest("GET", "/api/v1/workspaces/"+f.session.WorkspaceID+"/self-improvement", nil)
		req.Header.Set("Authorization", "Bearer "+f.token)
		done := make(chan struct{})
		go func() { defer close(done); r.ServeHTTP(w, req) }()
		defer func() { w.SetWriteDeadline(time.Now()); <-done }()
		select {
		case <-w.entered:
		case <-time.After(time.Second):
			t.Fatal("actual response never entered")
		}
		closed := make(chan error, 1)
		go func() { closed <- r.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(250 * time.Millisecond):
			w.SetWriteDeadline(time.Now())
			<-closed
			t.Fatal("Close did not interrupt/join original response writer")
		}
	})
}
func TestImproveHostRejectedBodiesAndForeignAuthority(t *testing.T) {
	f, r := newImproveHostFixture(t)
	body := newIssuesReviewBody()
	defer body.Close()
	req := httptest.NewRequest("PUT", "/api/v1/workspaces/"+f.session.WorkspaceID+"/self-improvement", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	assertIssuesReviewBodyUntouched(t, body)
	after := httptest.NewRecorder()
	r.ServeHTTP(after, req)
	if after.Code != 503 {
		t.Fatal(after.Code)
	}
	assertIssuesReviewBodyUntouched(t, body)
	if got, err := composeImprove(f.ctx, f.store, f.tokens, f.policy, f.bus, nil, transcript.RootsEnv{Isolated: true}); err == nil || got != nil {
		t.Fatal("missing actual Review accepted")
	}
	other, err := events.NewBus(4)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if got, err := composeImprove(f.ctx, f.store, f.tokens, f.policy, other, f.owner, transcript.RootsEnv{Isolated: true}); err == nil || got != nil {
		t.Fatal("foreign event authority accepted")
	}
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if got, err := composeImprove(ctx, f.store, f.tokens, f.policy, f.bus, f.owner, transcript.RootsEnv{Isolated: true}); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatal(got, err)
	}
}

func TestImproveHostRejectsActualForeignFeedbackAndValidationProfile(t *testing.T) {
	f := newReviewHostFixture(t)
	other := newReviewHostFixture(t)
	shadow := &reviewRuntime{runtime: f.owner.runtime, feedback: other.owner.feedback, ctx: f.owner.ctx}
	if owner, err := composeImprove(f.ctx, f.store, f.tokens, f.policy, f.bus, shadow, transcript.RootsEnv{Isolated: true}); err == nil || owner != nil {
		t.Fatal("foreign feedback state accepted")
	}
	if owner, err := composeImprove(f.ctx, f.store, other.tokens, f.policy, f.bus, f.owner, transcript.RootsEnv{Isolated: true}); err == nil || owner != nil {
		t.Fatal("foreign token authority accepted")
	}
	if owner, err := composeImprove(f.ctx, f.store, f.tokens, other.policy, f.bus, f.owner, transcript.RootsEnv{Isolated: true}); err == nil || owner != nil {
		t.Fatal("foreign policy authority accepted")
	}
	dir, err := ownedStateDirectory(f.ctx, f.store)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte(`{"validation_only":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if owner, err := composeImprove(f.ctx, f.store, f.tokens, f.policy, f.bus, f.owner, transcript.RootsEnv{Isolated: true}); err == nil || owner != nil {
		t.Fatal("validation-only profile activated")
	}
}
