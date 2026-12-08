package sharemanagement

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/auth"
	"testing"
)

func sourceRootOwnedShare(t *testing.T, f *shareFixture, role auth.Role) (auth.Context, string) {
	t.Helper()
	ctx := context.Background()
	if _, e := f.store.Writer.Exec(`UPDATE users SET is_root=1 WHERE id=?`, f.owner.ID); e != nil {
		t.Fatal(e)
	}
	repo := auth.New(f.store)
	raw, _, e := repo.IssueShareToken(ctx, f.owner.ID, f.session.ID, role, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	a, e := repo.Authenticate(ctx, raw)
	if e != nil {
		t.Fatal(e)
	}
	if a.RealUser.IsRoot {
		t.Fatal("share real_user must be non-root")
	}
	if a.EffectiveUser.IsRoot {
		t.Fatal("share effective_user must be non-root")
	}
	if a.Scope == nil || a.Scope.SessionID != f.session.ID {
		t.Fatal(a.Scope)
	}
	if a.Scope.Role != role {
		t.Fatal(a.Scope)
	}
	return a, raw
}
func TestSourceRootOwnedViewerShareSessionScopeMatrix(t *testing.T) {
	f := newShareFixture(t)
	a, _ := sourceRootOwnedShare(t, f, auth.Viewer)
	h := sourceActualSessionHTTP(t, f, a)
	for _, v := range []struct {
		name, method, path string
		status             int
	}{
		{"viewer_share_can_get_its_session", "GET", "/api/v1/sessions/" + f.session.ID, 200},
		{"viewer_share_cannot_input", "POST", "/api/v1/sessions/" + f.session.ID + "/input", 403},
		{"viewer_share_cannot_touch_other_session", "GET", "/api/v1/sessions/S2", 403},
		{"viewer_share_cannot_enumerate_sessions", "GET", "/api/v1/workspaces/W1/sessions", 403},
	} {
		t.Run(v.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(v.method, v.path, nil))
			if w.Code != v.status {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}
func TestSourceShareWhoamiReportsScopedRole(t *testing.T) {
	for _, role := range []auth.Role{auth.Viewer, auth.Editor} {
		t.Run(string(role), func(t *testing.T) {
			f := newShareFixture(t)
			_, raw := sourceRootOwnedShare(t, f, role)
			mailer, e := NewOTPMailer(context.Background(), f.store, f.s.o.Secrets, f.s.o.Transports)
			if e != nil {
				t.Fatal(e)
			}
			defer mailer.Close()
			h := sourcePublicAuth(t, f, mailer)
			r := httptest.NewRequest("GET", "/api/v1/share/whoami", nil)
			r.Header.Set("Authorization", "Bearer "+raw)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			var v map[string]string
			if e = json.Unmarshal(w.Body.Bytes(), &v); e != nil {
				t.Fatal(e)
			}
			if v["role"] != string(role) {
				t.Fatal(v)
			}
			if v["session_id"] != f.session.ID {
				t.Fatal(v)
			}
		})
	}
}
