package designhallhttp

import (
	"context"
	"fmt"
	"os"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"strings"
	"testing"
)

func sessionToken(t *testing.T, f *fixture, user, metadata string) string {
	t.Helper()
	id := "owned-" + user + "-" + fmt.Sprint(len(f.tokens))
	now := chronotime.Now().String()
	_, e := f.s.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES(?,'w1','agent','fixture','owned','running','/private-fixture',?,?,?,?)`, id, f.users[user], now, now, metadata)
	if e != nil {
		t.Fatal(e)
	}
	token, _, e := f.repo.IssueSessionAPIToken(context.Background(), f.users[user], id)
	if e != nil {
		t.Fatal(e)
	}
	name := "managed-" + id
	f.tokens[name] = token
	return name
}
func TestActualManagedRootInheritedAuthorityAndReadOnlyCeiling(t *testing.T) {
	f := setup(t)
	id, _ := created(t, f, "Owned", "<p>safe</p>")
	writable := sessionToken(t, f, "root", `{}`)
	readonly := sessionToken(t, f, "root", `{"read_only":true}`)
	path := "/design/artifacts/" + id
	code(t, js(f, writable, "PATCH", path, `{"title":"root agent edit"}`), 200)
	code(t, js(f, writable, "GET", "/design/admin/storage", ""), 200)
	code(t, js(f, writable, "PUT", "/design/admin/auto-tidy", `{"enabled":false}`), 200)
	code(t, js(f, writable, "POST", "/design/admin/prune", `{}`), 200)
	r := js(f, writable, "POST", path+"/approve", `{}`)
	code(t, r, 403)
	if !strings.Contains(r.Body.String(), "cannot administer Otto or decide a human approval") {
		t.Fatal(r.Body.String())
	}
	code(t, js(f, readonly, "PATCH", path, `{"title":"blocked"}`), 403)
	code(t, js(f, readonly, "GET", path, ""), 200)
	code(t, js(f, readonly, "HEAD", path, ""), 200)
	code(t, js(f, readonly, "POST", "/design/admin/prune", `{}`), 403)
	ar, _ := f.service.Store().RequireArtifact(context.Background(), id)
	if ar.Title != "root agent edit" {
		t.Fatal(ar.Title)
	}
}
func TestRealShareAndMCPTokenCeilingsPrecedeFeature(t *testing.T) {
	f := setup(t)
	id, _ := created(t, f, "Owned", "<p>safe</p>")
	managed := sessionToken(t, f, "root", `{}`)
	a, e := f.repo.Authenticate(context.Background(), f.tokens[managed])
	if e != nil || a.ManagedSessionID == nil {
		t.Fatal(e)
	}
	share, _, e := f.repo.IssueShareToken(context.Background(), f.users["root"], *a.ManagedSessionID, auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["share"] = share
	mcp, e := f.repo.IssueMCPToken(context.Background(), f.users["root"], nil)
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["mcp"] = mcp
	for _, user := range []string{"share", "mcp"} {
		r := js(f, user, "GET", "/design/artifacts/"+id, "")
		code(t, r, 403)
		if user == "mcp" && !strings.Contains(r.Body.String(), "mcp-restricted") {
			t.Fatal(r.Body.String())
		}
	}
	code(t, js(f, "share", "POST", "/design/artifacts/"+id+"/approve", `{}`), 403)
}
func TestAdminWorkspacePruneAndCrossWorkspaceSummaries(t *testing.T) {
	f := setup(t)
	id, _ := created(t, f, "Mine", "<p>safe</p>")
	code(t, js(f, "admin", "POST", "/design/admin/prune", `{}`), 403)
	r := js(f, "admin", "POST", "/design/admin/prune", `{"artifact_id":"`+id+`"}`)
	code(t, r, 200)
	if object(t, r)["applied"] != false {
		t.Fatal(r.Body.String())
	}
	r = js(f, "root", "POST", "/design/artifacts", `{"workspace_id":"w-denied","format":"html","title":"Hidden"}`)
	code(t, r, 201)
	hidden := object(t, r)["artifact"].(map[string]any)["id"].(string)
	code(t, js(f, "editor", "POST", "/design/artifacts/"+id+"/links", fmt.Sprintf(`{"rel":"references","dst_kind":"artifact","dst_id":%q}`, hidden)), 403)
	code(t, js(f, "root", "POST", "/design/artifacts/"+id+"/links", fmt.Sprintf(`{"rel":"references","dst_kind":"artifact","dst_id":%q}`, hidden)), 201)
	r = js(f, "viewer", "GET", "/design/artifacts/"+id+"/links", "")
	code(t, r, 200)
	v := object(t, r)
	if len(v["links"].([]any)) != 1 || len(v["artifacts"].([]any)) != 0 {
		t.Fatal(v)
	}
	r = js(f, "viewer", "GET", "/design/links?artifact_ids="+id+","+hidden+",missing", "")
	v = object(t, r)
	if len(v["links"].([]any)) != 1 || len(v["artifacts"].([]any)) != 0 {
		t.Fatal(v)
	}
}
func TestHEADContentLengthErrorsAndCacheFailures(t *testing.T) {
	f := setup(t)
	id, _ := created(t, f, "T", "<p>safe</p>")
	r := js(f, "editor", "HEAD", "/design/artifacts/"+id+"/content", "")
	code(t, r, 200)
	if r.Header().Get("Content-Length") != "11" {
		t.Fatal("source HEAD keeps buffered body length", r.Header())
	}
	ar, _ := f.service.Store().RequireArtifact(context.Background(), id)
	v, _ := f.service.HeadVersion(context.Background(), ar)
	if e := os.Remove(f.service.Blobs().Root() + "/" + v.BlobSHA256); e != nil {
		t.Fatal(e)
	}
	r = js(f, "editor", "GET", "/design/artifacts/"+id+"/content", "")
	code(t, r, 404)
	if r.Header().Get("ETag") != "" || r.Header().Get("Cache-Control") != "" {
		t.Fatal("failed read got success cache headers", r.Header())
	}
}
