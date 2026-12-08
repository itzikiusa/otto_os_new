package browserhttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"testing"
)

func TestBrowserProtectedMethodFallbackRunsSourceAdmission(t *testing.T) {
	assist, _, _, _, _, _ := assistSetup(t)
	live := newLiveFixture(t)
	for _, tc := range []struct {
		name, path, allow string
		h                 http.Handler
		resolve           func(func(*http.Request) (auth.Context, error))
	}{
		{"reader", "/api/v1/workspaces/missing/browser/tabs", "GET,HEAD,POST", assist.base, func(f func(*http.Request) (auth.Context, error)) { assist.base.o.Resolve = f }},
		{"assist", "/api/v1/browser/proxy-ticket", "POST", assist, func(f func(*http.Request) (auth.Context, error)) { assist.base.o.Resolve = f }},
		{"live", "/api/v1/browser/tabs/%ff/live/nav", "POST", live.h, func(f func(*http.Request) (auth.Context, error)) { live.h.o.Resolve = f }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.resolve(func(*http.Request) (auth.Context, error) { return auth.Context{}, core.Error{Kind: core.Unauthorized} })
			if w := call(tc.h, "BREW", tc.path, "{"); w.Code != 401 {
				t.Fatalf("source auth before fallback: %d %s", w.Code, w.Body.String())
			}
			tc.resolve(func(*http.Request) (auth.Context, error) {
				return auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}, MCPOnly: true}, nil
			})
			if w := call(tc.h, "BREW", tc.path, "{"); w.Code != 403 {
				t.Fatalf("source MCP before fallback: %d %s", w.Code, w.Body.String())
			}
			tc.resolve(func(*http.Request) (auth.Context, error) {
				return auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}, nil
			})
			if w := call(tc.h, "BREW", tc.path, "{"); w.Code != 405 || w.Header().Get("Allow") != tc.allow {
				t.Fatalf("source fallback avoids handler extraction/lookup: %d %s %s", w.Code, w.Header().Get("Allow"), w.Body.String())
			}
		})
	}
}

func TestBrowserLiveAdminWritesRequireHumanCredential(t *testing.T) {
	f := newLiveFixture(t)
	managed := "managed"
	f.actor.ManagedSessionID = &managed
	for _, tc := range []struct{ method, path string }{{"PUT", "/api/v1/browser/live/settings"}, {"POST", "/api/v1/browser/live/install"}, {"BREW", "/api/v1/browser/live/settings"}} {
		w := liveCall(f.h, tc.method, tc.path, "{")
		if w.Code != 403 || f.provider.started {
			t.Fatalf("source human administration guard: %s %d runtime=%v %s", tc.path, w.Code, f.provider.started, w.Body.String())
		}
	}
}
