package assistanthttp

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"otto/internal/auth"
)

func TestPA572TaskActionDispatchRequiresPerson(t *testing.T) {
	f := fixture(t)
	session := "fixture-session"
	person := auth.Context{RealUser: f.root, EffectiveUser: f.root}
	cases := []struct {
		name  string
		apply func(*auth.Context)
		want  int
	}{
		{"person", func(*auth.Context) {}, http.StatusNotFound},
		{"managed", func(a *auth.Context) { a.ManagedSessionID = &session }, http.StatusForbidden},
		{"bound MCP", func(a *auth.Context) { a.MCPSessionID = &session }, http.StatusForbidden},
		{"MCP only", func(a *auth.Context) { a.MCPOnly = true }, http.StatusForbidden},
		{"MCP scope", func(a *auth.Context) { a.MCPScope = &auth.MCPScope{} }, http.StatusForbidden},
		{"share", func(a *auth.Context) { a.Scope = &auth.SessionScope{} }, http.StatusForbidden},
	}
	for _, action := range []string{"approve", "deny", "takeover", "handback", "cancel"} {
		for _, tc := range cases {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				credential := person
				tc.apply(&credential)
				w := httptest.NewRecorder()
				// The task is deliberately absent. No decision or task transition
				// can run even if a transport incorrectly admits the caller.
				r := httptest.NewRequest(http.MethodPost, "/", nil)
				f.handler.dispatch(w, r, credential, "action", map[string]string{"id": "missing-fixture-task", "action": action})
				if w.Code != tc.want {
					t.Fatalf("status %d, expected %d", w.Code, tc.want)
				}
			})
		}
	}
}
