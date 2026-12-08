package daemon

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/design/site"
	"otto/internal/designhall"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type sitesHostFixture struct {
	base     *designHallHostFixture
	design   *designHallRuntime
	runtime  *sitesRuntime
	handler  http.Handler
	artifact designhall.SaveResult
}

func newSitesHostFixture(t *testing.T) *sitesHostFixture {
	t.Helper()
	f := newDesignHallHostFixture(t)
	design := f.compose(t, context.Background())
	r, e := composeSites(context.Background(), f.store, f.tokens, f.policy, f.bus, design)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := design.service.CreateArtifact(context.Background(), designhall.CreateInput{WorkspaceID: f.workspace, Format: "otto-site", Title: "Private Site", Content: []byte(`{"type":"otto-site","version":1,"title":"Private Site","pages":[{"id":"home","sections":[{"id":"hero","block":"hero/centered","props":{"headline":"Owned homepage"}}]},{"id":"other","slug":"other","sections":[{"id":"hero2","block":"hero/centered","props":{"headline":"Owned second page"}}]}]}`), CreatedBy: a.EffectiveUser.ID, Author: designhall.UserAuthor(a.EffectiveUser.ID), Meta: json.RawMessage(`{}`), Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	h := dispatchSites(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	return &sitesHostFixture{f, design, r, h, saved}
}
func TestSitesHostActualSharedServiceLocalPublicationZIPAndPreview(t *testing.T) {
	f := newSitesHostFixture(t)
	path := "/api/v1/design/artifacts/" + f.artifact.Artifact.ID
	if f.runtime.service != f.design.service {
		t.Fatal("duplicate design service")
	}
	if f.design.leaf.Handles(f.base.request("POST", path+"/export", `{}`)) {
		t.Fatal("base Design handler unexpectedly owns site")
	}
	status(t, call(t, f.handler, "GET", path+"/preview", "", "", nil), 401)
	local := call(t, f.handler, "POST", path+"/export", `{"target":"local"}`, f.base.token, nil)
	status(t, local, 200)
	var published site.SiteLocalResponse
	if e := json.Unmarshal(local.Body.Bytes(), &published); e != nil {
		t.Fatal(e)
	}
	if published.Publish.VersionID != f.artifact.Version.ID || len(published.Pages) != 2 || !strings.HasPrefix(published.URL, path+"/preview?publish=") {
		t.Fatal(local.Body.String())
	}
	for i, page := range published.Pages {
		w := call(t, f.handler, "GET", page.URL, "", f.base.token, nil)
		status(t, w, 200)
		want := "Owned homepage"
		if i == 1 {
			want = "Owned second page"
		}
		if !strings.Contains(w.Body.String(), want) || w.Header().Get("Content-Security-Policy") != site.PreviewCSP || w.Header().Get("X-Design-Version") != f.artifact.Version.ID {
			t.Fatal(w.Header(), w.Body.String())
		}
	}
	head := call(t, f.handler, "HEAD", published.URL, "", f.base.token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal(head.Header(), head.Body.String())
	}
	archive := call(t, f.handler, "POST", path+"/export", `{"target":"zip"}`, f.base.token, nil)
	status(t, archive, 200)
	zr, e := zip.NewReader(bytes.NewReader(archive.Body.Bytes()), int64(archive.Body.Len()))
	if e != nil {
		t.Fatal(e)
	}
	files := map[string]bool{}
	for _, file := range zr.File {
		files[file.Name] = true
	}
	if !files["index.html"] || !files["other.html"] || !files["otto-publish.json"] || archive.Header().Get("X-Design-Publish") == "" {
		t.Fatal(files, archive.Header())
	}
	history := call(t, f.handler, "GET", path+"/publishes", "", f.base.token, nil)
	status(t, history, 200)
	var rows []designhall.DesignPublish
	if e = json.Unmarshal(history.Body.Bytes(), &rows); e != nil || len(rows) != 2 {
		t.Fatal(history.Body.String(), e)
	}
	status(t, call(t, f.handler, "POST", path+"/export", `{"target":"github"}`, f.base.token, nil), 400)
	rows, e = f.design.service.Store().ListPublishes(context.Background(), f.artifact.Artifact.ID)
	if e != nil || len(rows) != 2 {
		t.Fatal("unsupported target created publish", rows, e)
	}
	for _, rt := range sitesRoutes {
		p := strings.ReplaceAll(strings.ReplaceAll(rt.path, ":id", f.artifact.Artifact.ID), ":page", "other")
		status(t, call(t, f.handler, "OPTIONS", p, "", "", nil), 405)
	}
	if len(sitesRoutes) != 4 {
		t.Fatal(len(sitesRoutes))
	}
	status(t, call(t, f.handler, "GET", path+"/preview/", "", f.base.token, nil), 418)
	f.runtime.Close()
	head = call(t, f.handler, "HEAD", path+"/publishes", "", f.base.token, nil)
	status(t, head, 503)
	if head.Body.Len() != 0 {
		t.Fatal("late HEAD body")
	}
	status(t, call(t, f.design, "GET", path, "", f.base.token, nil), 200)
	if e = f.base.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("closed borrowed state", e)
	}
}
func TestSitesHostRequiredSameAuthorityAndMarkerBeforeConstruction(t *testing.T) {
	f := newDesignHallHostFixture(t)
	design := f.compose(t, context.Background())
	foreign := newDesignHallHostFixture(t)
	other := foreign.compose(t, context.Background())
	for _, name := range []string{"nilparent", "canceled", "nildesign", "foreignauth", "foreigndesign", "missingpolicy"} {
		ctx := context.Background()
		tokens := f.tokens
		parent := design
		policy := f.policy
		switch name {
		case "nilparent":
			ctx = nil
		case "canceled":
			c, cancel := context.WithCancel(ctx)
			cancel()
			ctx = c
		case "nildesign":
			parent = nil
		case "foreignauth":
			tokens = foreign.tokens
		case "foreigndesign":
			parent = other
		case "missingpolicy":
			policy = authRoutePolicy{}
		}
		if r, e := composeSites(ctx, f.store, tokens, policy, f.bus, parent); e == nil {
			r.Close()
			t.Fatal(name)
		}
	}
	if e := os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private validation snapshot"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeSites(context.Background(), f.store, f.tokens, f.policy, f.bus, design); e == nil || !strings.Contains(e.Error(), "validation-only") {
		if r != nil {
			r.Close()
		}
		t.Fatal(r, e)
	}
	if e := design.ctx.Err(); e != nil {
		t.Fatal("composition changed borrowed lifetime", e)
	}
}
func TestSitesHostManagedMCPAndShareBeforeExtraction(t *testing.T) {
	f := newSitesHostFixture(t)
	ctx := context.Background()
	a, e := f.base.tokens.Authenticate(ctx, f.base.token)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.base.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.base.workspace, Kind: sessionmodel.Agent, Provider: "private-unlaunched", Title: "Private", CWD: t.TempDir(), CreatedBy: a.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := f.base.tokens.IssueSessionAPIToken(ctx, a.EffectiveUser.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := f.base.tokens.IssueMCPToken(ctx, a.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := f.base.tokens.IssueShareToken(ctx, a.EffectiveUser.ID, row.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/design/artifacts/" + f.artifact.Artifact.ID
	for _, tc := range []struct{ method, path, token, want string }{{"POST", path + "/export", managed, "read-only"}, {"GET", path + "/publishes", mcp, "mcp-restricted"}, {"GET", path + "/publishes", share, "share token is scoped"}} {
		w := call(t, f.handler, tc.method, tc.path, "{invalid", tc.token, nil)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
func TestSitesHostCloseInterruptsOriginalBodyAndWriterAndJoins(t *testing.T) {
	for _, caller := range []bool{false, true} {
		t.Run(map[bool]string{false: "owner", true: "caller"}[caller], func(t *testing.T) {
			f := newSitesHostFixture(t)
			body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := f.base.request("POST", "/api/v1/design/artifacts/"+f.artifact.Artifact.ID+"/export", "").WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			req.Body = body
			handled := make(chan struct{})
			go func() { defer close(handled); f.handler.ServeHTTP(httptest.NewRecorder(), req) }()
			select {
			case <-body.entered:
			case <-time.After(time.Second):
				close(body.release)
				t.Fatal("no actual body read")
			}
			if caller {
				cancel()
			}
			closed := make(chan struct{})
			go func() { f.runtime.Close(); close(closed) }()
			select {
			case <-body.closed:
			case <-time.After(time.Second):
				close(body.release)
				t.Fatal("original body not interrupted")
			}
			select {
			case <-closed:
				close(body.release)
				t.Fatal("callback not joined")
			default:
			}
			close(body.release)
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("Close not joined")
			}
			<-handled
			late := &automationUntouchedBody{}
			req = httptest.NewRequest("POST", "/api/v1/design/artifacts/private/export", late)
			f.runtime.ServeHTTP(httptest.NewRecorder(), req)
			if late.reads != 0 || late.closes != 0 {
				t.Fatal("late caller body touched")
			}
		})
	}
	for _, caller := range []bool{false, true} {
		t.Run(map[bool]string{false: "ownerwriter", true: "callerwriter"}[caller], func(t *testing.T) {
			f := newSitesHostFixture(t)
			ownedReturned := make(chan struct{})
			ownedHandler := f.runtime.handler
			f.runtime.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(ownedReturned)
				ownedHandler.ServeHTTP(w, r)
			})
			writer := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := f.base.request("GET", "/api/v1/design/artifacts/"+f.artifact.Artifact.ID+"/publishes", "").WithContext(ctx)
			handled := make(chan struct{})
			go func() { defer close(handled); f.handler.ServeHTTP(writer, req) }()
			defer func() { _ = writer.SetWriteDeadline(time.Now()); <-handled }()
			select {
			case <-writer.entered:
			case <-time.After(time.Second):
				t.Fatal("actual history response did not write")
			}
			if caller {
				cancel()
			}
			closed := make(chan struct{})
			closeBudget := time.NewTimer(time.Second)
			defer closeBudget.Stop()
			go func() { f.runtime.Close(); close(closed) }()
			select {
			case <-closed:
			case <-closeBudget.C:
				_ = writer.SetWriteDeadline(time.Now())
				<-closed
				t.Fatal("original writer not interrupted")
			}
			select {
			case <-ownedReturned:
			default:
				t.Fatal("owned handler survived Close")
			}
			// Close joins the owned handler. Its caller's outer defer is a
			// separate notification; join it within the SAME one-second budget.
			select {
			case <-handled:
			case <-closeBudget.C:
				t.Fatal("handler caller did not unwind after Close")
			}
		})
	}
}
