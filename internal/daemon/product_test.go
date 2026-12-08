package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"testing"
)

func privateProductHost(t *testing.T) (*usageHostFixture, productHostOptions) {
	t.Helper()
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), IngestBase: f.opts.APIOrigin, Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	u := f.compose(t)
	turns := agentrun.NewService(f.manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	m, e := composeMemory(context.Background(), f.store, BootOptions{Environment: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { m.Close() })
	return f, productHostOptions{Repository: productrepo.New(f.store), Issues: issues.NewRepository(f.store), Secrets: secrets.NewFileStore(t.TempDir()), Manager: f.manager, Turns: turns, Library: contextengine.NewLibrary(t.TempDir()), Providers: providers, Usage: u, Memory: m, Home: f.opts.Home, TempDir: t.TempDir()}
}
func TestProductHostBorrowsSelectedAuthoritiesAndServesActualDraft(t *testing.T) {
	f, o := privateProductHost(t)
	r, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	if r.repo != o.Repository || !r.service.UsesRepository(o.Repository) {
		t.Fatal("replaced selected Product repository")
	}
	h := dispatchProduct(http.NotFoundHandler(), r)
	path := "/api/v1/workspaces/" + f.session.WorkspaceID + "/product/drafts"
	w := usageHostRequest(h, "POST", path, `{"title":"Real Product host"}`, f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var d product.ProductStoryDetail
	if e = json.Unmarshal(w.Body.Bytes(), &d); e != nil {
		t.Fatal(e)
	}
	actual, e := o.Repository.GetStory(context.Background(), d.Story.ID)
	if e != nil || actual.Title != "Real Product host" {
		t.Fatal(actual, e)
	}
	if w = usageHostRequest(h, "GET", "/api/v1/product/stories/"+actual.ID, "", ""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if w = usageHostRequest(h, "GET", "/api/v1/product/stories/"+actual.ID, "", f.token); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = o.Repository.GetStory(context.Background(), actual.ID); e != nil {
		t.Fatal("closed borrowed Store", e)
	}
	if e = o.Turns.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}
func TestProductHostRejectsForeignAuthoritiesBeforeAdmission(t *testing.T) {
	f, o := privateProductHost(t)
	for _, change := range []func(*productHostOptions){func(p *productHostOptions) { p.Home = p.Home + "/.." }, func(p *productHostOptions) { p.Turns = agentrun.NewService(nil) }, func(p *productHostOptions) { p.Providers = meta.NewRegistry(nil, meta.Host{}) }, func(p *productHostOptions) { p.Issues = issues.NewRepository(nil) }, func(p *productHostOptions) { p.Repository = productrepo.New(nil) }, func(p *productHostOptions) { p.Memory = nil }, func(p *productHostOptions) { p.Library = nil }, func(p *productHostOptions) { p.Usage = nil }} {
		bad := o
		change(&bad)
		r, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, bad)
		if e == nil || r != nil {
			if r != nil {
				r.Close(context.Background())
			}
			t.Fatal("foreign dependency admitted", e)
		}
	}
}
