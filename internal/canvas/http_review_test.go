package canvas

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"otto/internal/auth"
	"otto/internal/core"
)

func TestHTTPReviewRejectsTypedNilPolicy(t *testing.T) {
	f := canvasHTTPSetup(t)
	o := f.options
	var missing *canvasHTTPPolicy
	o.Policy = missing
	if handler, err := NewHTTP(o); err == nil || handler != nil {
		t.Fatalf("typed-nil required policy accepted: handler=%T error=%v", handler, err)
	}
}

func TestHTTPReviewCredentialGuardPrecedesScopeButScopePrecedesGrants(t *testing.T) {
	f := canvasHTTPSetup(t)
	for _, denyGuard := range []bool{false, true} {
		t.Run(map[bool]string{false: "scope-before-feature-grant", true: "managed-readonly-before-scope"}[denyGuard], func(t *testing.T) {
			o := f.options
			o.Resolve = func(*http.Request) (auth.Context, error) {
				// Authenticate a real token, then supply combined credential facts
				// to isolate the source middleware's ordered independent branches.
				a, err := auth.New(f.store).Authenticate(context.Background(), f.tokens["denied"])
				sid := "session"
				a.ManagedSessionID = &sid
				a.Scope = &auth.SessionScope{SessionID: sid, Role: auth.Viewer}
				return a, err
			}
			calls := 0
			o.Policy = NewHTTPPolicy(f.store, func(r *http.Request, _ auth.Context, _ string) error {
				calls++
				if got := auth.RequestCredentialFrom(r.Context()); got != (auth.RequestCredential{Agent: true, RootWithheld: true}) {
					t.Errorf("combined share/managed credential metadata: %+v", got)
				}
				if denyGuard {
					return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
				}
				return nil
			})
			var err error
			f.h, err = NewHTTP(o)
			if err != nil {
				t.Fatal(err)
			}
			w := f.call(t, "denied", "POST", "/api/v1/workspaces/w1/canvas/scenes", `{"title":"private"}`)
			canvasStatus(t, w, 403)
			want := "share token is scoped to a single session"
			if denyGuard {
				want = "this agent session is read-only"
			}
			if !strings.Contains(w.Body.String(), want) || calls != 1 {
				t.Fatalf("source credential→scope→feature order: guard calls=%d body=%s, want %q", calls, w.Body.String(), want)
			}
		})
	}
}
