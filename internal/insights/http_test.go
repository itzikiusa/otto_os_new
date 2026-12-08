package insights

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"path/filepath"
	"strings"
	"testing"
)

type httpFixture struct {
	*serviceFixture
	h      http.Handler
	tokens map[string]string
}

func newHTTPFixture(t *testing.T) *httpFixture {
	t.Helper()
	f := newFixture(t)
	tokens := map[string]string{}
	repo := auth.New(f.store)
	for _, name := range []string{"root", "member", "denied"} {
		u, e := identity.New(f.store).Create(context.Background(), name, "unused", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		if name != "denied" {
			if e := access.NewGrantsRepo(f.store).SetGrants(context.Background(), u.ID, []access.Grant{{Feature: access.Insights, Capability: access.Admin}}); e != nil {
				t.Fatal(e)
			}
		}
		token, _, e := repo.IssueAPIToken(context.Background(), u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		tokens[name] = token
	}
	policy, e := agentpolicy.New(agentpolicy.Options{Store: f.store, Events: f.bus, BootID: "insights-private"})
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewHTTP(HTTPOptions{Service: f.s, Resolve: func(r *http.Request) (auth.Context, error) {
		return repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, a auth.Context, p string) error {
		if agentpolicy.ReadOnlyRouteAllowed(r.Method, p) {
			return nil
		}
		sid := a.ManagedSessionID
		if sid == nil {
			sid = a.MCPSessionID
		}
		if sid != nil {
			readOnly := policy.SessionReadOnly(r.Context(), *sid)
			if readOnly == nil || *readOnly {
				return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
			}
		}
		return nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	return &httpFixture{f, h, tokens}
}
func (f *httpFixture) call(method, path, user, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func expectStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("got%d want%d %s", w.Code, want, w.Body.String())
	}
}
func TestHTTPSourceBindingsAuthEveryHeadAndRootExtractionOrder(t *testing.T) {
	f := newHTTPFixture(t)
	if len(HTTPBindings()) != 8 {
		t.Fatal(HTTPBindings())
	}
	for _, b := range HTTPBindings() {
		p := strings.ReplaceAll(b.Pattern, "{id}", "missing")
		expectStatus(t, f.call(b.Method, p, "", ""), 401)
		if b.Method == "GET" {
			w := f.call("HEAD", p, "", "")
			expectStatus(t, w, 401)
			if w.Body.Len() != 0 {
				t.Fatal("HEAD body")
			}
		}
	}
	expectStatus(t, f.call("GET", "/api/v1/insights/config", "denied", ""), 403)
	expectStatus(t, f.call("PUT", "/api/v1/insights/config", "member", "{invalid"), 400)
	expectStatus(t, f.call("PUT", "/api/v1/insights/config", "member", `{}`), 403)
	expectStatus(t, f.call("PUT", "/api/v1/insights/config", "root", `{"daily":true}`), 200)
	w := f.call("GET", "/api/v1/insights/config", "root", "")
	expectStatus(t, w, 200)
	var view map[string]any
	if json.Unmarshal(w.Body.Bytes(), &view) != nil || view["daily"] != true || view["schedule_status"] == nil {
		t.Fatal(w.Body.String())
	}
	expectStatus(t, f.call("DELETE", "/api/v1/insights/config", "", ""), 405)
}
func TestHTTPSourceReportsQueriesContainmentAndMissingSkillResponse(t *testing.T) {
	f := newHTTPFixture(t)
	put(t, filepath.Join(f.s.Directory(), "daily/report-daily-20261010_20261010.html"), "<h1>private report</h1>")
	for _, path := range []string{"/api/v1/insights/reports?limit=0", "/api/v1/insights/reports?offset=%2B0&latest=true", "/api/v1/insights/report-status?key=daily:20261010_20261010"} {
		expectStatus(t, f.call("GET", path, "member", ""), 200)
	}
	for _, path := range []string{"/api/v1/insights/reports?limit=-1", "/api/v1/insights/reports?limit=1&limit=2", "/api/v1/insights/reports?summaries=1", "/api/v1/insights/report-status", "/api/v1/insights/report-status?key=daily:../../outside", "/api/v1/insights/report"} {
		expectStatus(t, f.call("GET", path, "member", ""), 400)
	}
	outside := filepath.Join(t.TempDir(), "secret.html")
	put(t, outside, "private outside")
	expectStatus(t, f.call("GET", "/api/v1/insights/report?path="+outside, "member", ""), 403)
	inside := filepath.Join(f.s.Directory(), "daily/report-daily-20261010_20261010.html")
	w := f.call("GET", "/api/v1/insights/report?path="+inside, "member", "")
	expectStatus(t, w, 200)
	if w.Body.String() != "<h1>private report</h1>" || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatal(w.Header(), w.Body.String())
	}
	w = f.call("POST", "/api/v1/insights/run", "root", `{"period":"day"}`)
	expectStatus(t, w, 200)
	var run map[string]any
	json.Unmarshal(w.Body.Bytes(), &run)
	if run["started"] != false || run["report_revision"] != nil || run["reason"] == nil {
		t.Fatal(run)
	}
	if _, present := run["run_id"]; present {
		t.Fatal(run)
	}
	expectStatus(t, f.call("POST", "/api/v1/insights/run", "root", `{"period":"year"}`), 400)
	expectStatus(t, f.call("POST", "/api/v1/insights/runs/%FF/cancel", "root", ""), 400)
	expectStatus(t, f.call("POST", "/api/v1/insights/runs/missing/cancel", "root", "ignored"), 404)
}

func TestSavedReportPreviewUsesWorkerOnlyAfterAuthAndKeepsLegacyArchive(t *testing.T) {
	f := newHTTPFixture(t)
	dir := f.s.Directory()
	const key = "daily:20261010_20261010"
	cadence := filepath.Join(dir, "daily")
	html := filepath.Join(cadence, "report-daily-20261010_20261010.html")
	md := filepath.Join(cadence, "summary-daily-20261010_20261010.md")
	const htmlBody = "<h1>Original report</h1>\r\n"
	const markdown = "---\ntitle: archive preview\n---\nPrivate fixture body"
	put(t, html, htmlBody)
	put(t, md, markdown)
	native, err := ReportStatusAt(dir, key, true)
	if err != nil || native.Report == nil {
		t.Fatal(native, err)
	}

	var calls int
	stale := false
	f.h.(*httpHandler).o.ReadSavedReport = func(_ context.Context, gotDir, gotKey string) (ReportStatus, bool) {
		calls++
		if gotDir != dir || gotKey != key {
			t.Fatal("non-host worker input", gotDir, gotKey)
		}
		if stale {
			put(t, md, "newer read after worker started")
		}
		view := *native.Report
		view.Summary = "worker sentinel"
		return ReportStatus{Report: &view, HTMLRevision: native.HTMLRevision}, true
	}

	p := "/api/v1/insights/report-status?key=" + url.QueryEscape(key)
	expectStatus(t, f.call("GET", p+"&summary=true", "", ""), 401)
	expectStatus(t, f.call("GET", p+"&summary=true", "denied", ""), 403)
	expectStatus(t, f.call("GET", "/api/v1/insights/report-status?key=bad&summary=true", "member", ""), 400)
	expectStatus(t, f.call("GET", p, "member", ""), 200)
	if calls != 0 {
		t.Fatal("worker ran before the saved-summary path was authorized")
	}
	w := f.call("GET", p+"&summary=true", "member", "")
	expectStatus(t, w, 200)
	if calls != 1 || !strings.Contains(w.Body.String(), "worker sentinel") {
		t.Fatal("normal saved preview did not use the worker result", calls, w.Body.String())
	}

	stale = true
	w = f.call("GET", p+"&summary=true", "member", "")
	expectStatus(t, w, 200)
	if calls != 2 || !strings.Contains(w.Body.String(), "newer read after worker started") {
		t.Fatal("changed archive used a stale worker projection", calls, w.Body.String())
	}
	if err := os.Remove(md); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(dir, "weekly", "shared.md")
	put(t, shared, markdown)
	if err := os.Symlink("../weekly/shared.md", md); err != nil {
		t.Fatal(err)
	}
	w = f.call("GET", p+"&summary=true", "member", "")
	expectStatus(t, w, 200)
	var got ReportStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || calls != 2 ||
		got.Report == nil || got.Report.Summary != markdown {
		t.Fatal("native archive link or raw frontmatter lost", calls, w.Body.String(), err)
	}
	w = f.call("GET", "/api/v1/insights/report?path="+url.QueryEscape(html), "member", "")
	expectStatus(t, w, 200)
	if w.Body.String() != htmlBody || w.Header().Get("Content-Type") != "text/html; charset=utf-8" || calls != 2 {
		t.Fatal("HTML leaf changed", w.Header(), w.Body.String(), calls)
	}
}
