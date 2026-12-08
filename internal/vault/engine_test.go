package vault

import (
	"context"
	"os"
	"otto/internal/secretpaths"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func engineFixture(t *testing.T) (*Engine, string) {
	t.Helper()
	_, pool := storeFixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	policy := secretpaths.NewProtectedSet(secretpaths.Env{Home: home, DataDir: filepath.Join(home, "otto-data")})
	eng, e := New(context.Background(), pool, Options{Home: &home, Policy: policy, DisableWatch: true})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(eng.Close)
	root := t.TempDir()
	for _, dir := range []string{"services", "runbooks", "assets", "empty"} {
		if e = os.MkdirAll(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for path, body := range map[string]string{
		"index.md":               "---\nokf_version: \"0.1\"\n---\n\n# Bundle\n\n* [Auth API](services/auth-api.md) - Issues JWTs.\n",
		"log.md":                 "# Update Log\n\n## 2026-07-10\n* **Creation**: seeded bundle.\n",
		"services/auth-api.md":   "---\ntype: Service\ntitle: Auth API\ndescription: Issues and verifies JWTs.\ntags: [auth, security]\naliases: [The Auth Service]\ntimestamp: 2026-07-10T10:00:00Z\n---\n\n# Overview\n\nTrust root for [Orders API](/services/orders-api.md) and [[deploy|Deploy Runbook]].\nDiagram: ![[assets/arch.png]] and a broken [[Missing Note]].\nAlso #jwt inline.\n",
		"services/orders-api.md": "---\ntype: Service\ntitle: Orders API\ndescription: Takes orders.\ntags: [orders]\ntimestamp: 2026-07-10T10:00:00Z\n---\n\nCalls [auth](auth-api.md) before charging.\n",
		"runbooks/deploy.md":     "---\ntype: Runbook\ntitle: Deploy Runbook\ndescription: How we ship.\ntimestamp: 2026-07-10T10:00:00Z\n---\n\nShip [[auth-api]] carefully. #oncall\n",
		"assets/arch.png":        "PNG",
	} {
		if e = os.WriteFile(filepath.Join(root, path), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	return eng, root
}
func TestSourceEngineRegistrationScanGlobalMetadataAndNoopGeneration(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "ws-one", " Test Vault ", &root, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	st, e := eng.Store().Status(ctx, v.ID)
	if e != nil || st.Notes != 5 || st.Attachments != 1 || st.Unresolved != 1 {
		t.Fatal(st, e)
	}
	rows, e := eng.List(ctx, "entirely-different-workspace")
	if e != nil || len(rows) != 1 || rows[0].Name != "Test Vault" || rows[0].WSID != "ws-one" {
		t.Fatal(rows, e)
	}
	if _, e = eng.GetScoped(ctx, "other", v.ID); e != nil {
		t.Fatal(e)
	}
	cell := eng.generation(v.ID)
	before := cell.Load()
	if e = eng.Scan(ctx, v.ID); e != nil || cell.Load() != before {
		t.Fatal("unchanged scan changed generation", before, cell.Load(), e)
	}
	tags, e := eng.Tags(ctx, "other", v.ID)
	if e != nil {
		t.Fatal(e)
	}
	names := []string{}
	for _, tag := range tags {
		names = append(names, tag.Tag)
	}
	for _, want := range []string{"auth", "oncall", "jwt"} {
		if !contains(names, want) {
			t.Fatal(names)
		}
	}
	if e = eng.Unregister(ctx, "other", v.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(root, "services/auth-api.md")); e != nil {
		t.Fatal("unregister touched source", e)
	}
}
func TestSourceEngineDirectoriesSwitcherAndActualSearch(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Vault", &root, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	listing, e := eng.Dir(ctx, "w", v.ID, "")
	if e != nil {
		t.Fatal(e)
	}
	names := []string{}
	for _, entry := range listing.Entries {
		names = append(names, entry.Name)
	}
	if !contains(names, "empty") || !contains(names, "services") || !contains(names, "index.md") {
		t.Fatal(names)
	}
	services, e := eng.Dir(ctx, "w", v.ID, "services")
	if e != nil || len(services.Entries) != 2 {
		t.Fatal(services, e)
	}
	hits, e := eng.Switcher(ctx, "w", v.ID, "auth")
	if e != nil || len(hits) == 0 || hits[0].Path != "services/auth-api.md" {
		t.Fatal(hits, e)
	}
	hits, e = eng.Switcher(ctx, "w", v.ID, "the auth service")
	if e != nil || len(hits) == 0 || hits[0].Alias == nil {
		t.Fatal(hits, e)
	}
	hits, e = eng.Switcher(ctx, "w", v.ID, "")
	if e != nil || len(hits) != 3 {
		t.Fatal(hits, e)
	}
	for _, tc := range []struct{ q, want string }{{"tag:oncall", "runbooks/deploy.md"}, {"type:Runbook", "runbooks/deploy.md"}, {"path:runbooks", "runbooks/deploy.md"}} {
		got, e := eng.Search(ctx, "w", v.ID, SearchReq{Query: tc.q})
		if e != nil || len(got) != 1 || got[0].Path != tc.want {
			t.Fatal(tc, got, e)
		}
	}
}
func TestSourceEngineExternalEditsRepairLinksAndPruneOnlyCompletedWalk(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Vault", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, "Missing Note.md"), []byte("# Found"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	st, e := eng.Store().Status(ctx, v.ID)
	if e != nil || st.Unresolved != 0 || st.Notes != 6 {
		t.Fatal(st, e)
	}
	if e = os.Remove(filepath.Join(root, "services/orders-api.md")); e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	st, e = eng.Store().Status(ctx, v.ID)
	if e != nil || st.Notes != 5 || st.Unresolved != 1 {
		t.Fatal(st, e)
	}
	links, e := eng.Store().Outgoing(ctx, v.ID, "runbooks/deploy.md")
	if e != nil || len(links) != 1 || links[0].DstPath == nil || *links[0].DstPath != "services/auth-api.md" {
		t.Fatal(links, e)
	}
}
func TestSourceCheckRelativePathLiteralRules(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{{" ././a.md ", "a.md"}, {"a/b.md", "a/b.md"}, {"a%20b.md", "a%20b.md"}} {
		got, e := checkRel(tc.raw)
		if e != nil || got != tc.want {
			t.Fatal(tc, got, e)
		}
	}
	for _, raw := range []string{"", "/a", "../a", "a/../b", "a//b", "a/./b", "a\\b", "a\x00b", "a/.hidden/b"} {
		if _, e := checkRel(raw); e == nil {
			t.Fatal("accepted", raw)
		}
	}
	if !reflect.DeepEqual(ftsExpr(`one "two"`), `"one"* "two"*`) {
		t.Fatal("source FTS quotes")
	}
}

func waitScans(t *testing.T, e *Engine) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		e.mu.Lock()
		idle := len(e.pending) == 0
		e.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("owned background scans did not settle")
		}
		time.Sleep(time.Millisecond)
	}
}
