package browserhttp

import (
	"context"
	"otto/internal/access"
	"otto/internal/identity"
	"testing"
)

// Source policy.rs uses method==GET for the feature tier, while the handler
// retains Viewer workspace membership and the safe HEAD/read-only axis.
func TestBrowserListHEADRequiresEditFeatureButViewerWorkspace(t *testing.T) {
	f := setup(t)
	for _, q := range []string{
		`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('member','member','fixture','Member',0,'2026-01-01T00:00:00Z')`,
		`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','W','/fixture','2026-01-01T00:00:00Z')`,
		`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','member','viewer')`,
	} {
		if _, e := f.store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	f.actor.EffectiveUser = identity.User{ID: "member"}
	grants := access.NewGrantsRepo(f.store)
	for _, cap := range []access.Capability{access.View, access.Edit} {
		if e := grants.SetGrants(context.Background(), "member", []access.Grant{{Feature: access.Browser, Capability: cap}}); e != nil {
			t.Fatal(e)
		}
		for _, path := range []string{"/api/v1/workspaces/w/browser/tabs", "/api/v1/workspaces/w/browser/annotations"} {
			if w := call(f.h, "GET", path, ""); w.Code != 200 {
				t.Fatal("GET", cap, path, w.Code, w.Body.String())
			}
			w := call(f.h, "HEAD", path, "")
			want := 200
			if cap == access.View {
				want = 403
			}
			if w.Code != want || w.Body.Len() != 0 {
				t.Fatal("HEAD", cap, path, w.Code, w.Body.String(), "want", want)
			}
		}
	}
}
