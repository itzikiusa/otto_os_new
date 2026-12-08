package daemon

import (
	"context"
	"io"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/review"
	"strings"
	"testing"
)

type independentReviewUntouchedBody struct{ read, closed int }

func (b *independentReviewUntouchedBody) Read([]byte) (int, error) { b.read++; return 0, io.EOF }
func (b *independentReviewUntouchedBody) Close() error             { b.closed++; return nil }
func TestIndependentReviewHostActualScopedTokensDenyAll28BeforeBodies(t *testing.T) {
	f := newReviewHostFixture(t)
	ctx := context.Background()
	share, _, e := f.tokens.IssueShareToken(ctx, f.ownerID(), f.session.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	otp, _, _, e := f.tokens.IssueShareOTPToken(ctx, f.ownerID(), f.session.ID, auth.Viewer, 3600, nil, "private@example.invalid")
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := f.tokens.IssueMCPToken(ctx, f.ownerID(), nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, credential := range []struct{ name, token string }{{"share", share}, {"otp", otp}, {"mcp", mcp}} {
		for _, route := range review.HTTPBindings() {
			t.Run(credential.name+route.Method+route.Pattern, func(t *testing.T) {
				body := &independentReviewUntouchedBody{}
				req := httptest.NewRequest(route.Method, route.Pattern, nil)
				req.Body = body
				req.Header.Set("Authorization", "Bearer "+credential.token)
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				f.owner.ServeHTTP(w, req)
				if w.Code != 403 {
					t.Fatalf("%d %s", w.Code, w.Body.String())
				}
				want := "share token is scoped"
				write := route.Method != "GET" && route.Method != "HEAD" && route.Method != "OPTIONS"
				admin := route.Pattern == "/api/v1/settings/pr-review" || route.Pattern == "/api/v1/settings/pr-review/presets" || route.Pattern == "/api/v1/pr-review-comments/{cid}/approve"
				if credential.name == "otp" {
					want = "share requires email-OTP"
				}
				if write && admin {
					want = "cannot administer Otto"
				}
				if credential.name == "mcp" {
					want = "mcp-restricted token"
				}
				if !strings.Contains(w.Body.String(), want) {
					t.Fatal("source precedence", want, w.Body.String())
				}
				if body.read != 0 || body.closed != 0 {
					t.Fatal("rejected original body touched", body.read, body.closed)
				}
			})
		}
	}
	req := httptest.NewRequest("HEAD", "/api/v1/settings/pr-review", nil)
	req.Header.Set("Authorization", "Bearer "+share)
	w := httptest.NewRecorder()
	f.owner.ServeHTTP(w, req)
	if w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal("denied HEAD leaked", w.Code, w.Body.String())
	}
}
