package daemon

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/contextengine"
	"otto/internal/identity"
	"otto/internal/insightsarchive"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/spa"
)

func TestInsightsEditionMountedSavedPreviewAndFallback(t *testing.T) {
	ctx := context.Background()
	f := newNotificationHostFixture(t)
	home := t.TempDir()
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{DataDir: f.dir, Home: home, Isolated: true})
	options := insightsHostOptions{Home: home, Library: contextengine.NewLibrary(filepath.Join(f.dir, "library")), Providers: providers}
	policy := authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(f.store)}
	mount := func(options insightsHostOptions) (*insightsRuntime, http.Handler) {
		t.Helper()
		owner, err := composeInsights(ctx, f.store, f.tokens, policy, manager, f.bus, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = owner.Close(ctx) })
		other := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
		return owner, dispatchInsights(other, owner)
	}
	const key = "daily:20261201_20261201"
	const path = "/api/v1/insights/report-status"
	archive := filepath.Join(f.dir, "insights")
	day := filepath.Join(archive, "daily")
	const stem = "daily-20261201_20261201"
	html := filepath.Join(day, "report-"+stem+".html")
	artifacts := map[string]string{
		html: "<p>saved report</p>",
		filepath.Join(day, "summary-"+stem+".md"):      "archived fixture summary",
		filepath.Join(day, "metrics-"+stem+".json"):    "{}",
		filepath.Join(day, "completion-"+stem+".json"): `{"complete":true,"run_id":"private-completion-id"}`,
		filepath.Join(archive, "index.json"):           `{"series":[]}`,
		filepath.Join(archive, "config.json"):          `{"daily":true}`, // Never activate or rewrite the saved schedule.
	}
	at := time.Date(2026, 12, 1, 16, 5, 0, 0, time.UTC)
	if err := os.MkdirAll(day, 0700); err != nil {
		t.Fatal(err)
	}
	for path, body := range artifacts {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	target := path + "?key=" + url.QueryEscape(key) + "&summary=true"
	if !builtinInsightsEditionDisabled {
		native, h := mount(options)
		w := call(t, h, "GET", target, "", f.token, nil)
		status(t, w, 200)
		if !strings.Contains(w.Body.String(), "archived fixture summary") {
			t.Fatal("default archive reader changed", w.Body.String())
		}
		_ = native.Close(ctx)
	}
	const latest = "/api/v1/insights/reports?latest=true&summaries=true"
	options.disableBuiltin = true
	_, absent := mount(options)
	w := call(t, absent, "GET", target, "", f.token, nil)
	status(t, w, http.StatusNotImplemented)
	if jsonBody(t, w)["code"] != "feature_disabled" {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, absent, "GET", latest, "", f.token, nil), 501)
	info, err := os.Stat(html)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	decline := false
	badRevision := false
	options.ReadSavedReport = func(_ context.Context, dir, selected string) (insightsarchive.ReportStatus, bool) {
		seen++
		if dir != archive || selected != key {
			t.Fatalf("worker received a different host archive or key: %q %q", dir, selected)
		}
		revision := insightsarchive.Revision(info)
		if badRevision {
			revision = nil
		}
		return insightsarchive.ReportStatus{HTMLRevision: revision, Report: &insightsarchive.ReportView{
			Kind: "daily", PeriodStart: "2026-12-01", PeriodEnd: "2026-12-01", HTMLPath: &html,
			// The saved-report wire format uses an explicit UTC offset.
			Summary: "verified installed preview", CreatedAt: "2026-12-01T16:05:00+00:00",
		}}, !decline
	}
	latestCalls := 0
	options.ReadLatestReports = func(_ context.Context, root string) ([]insightsarchive.ReportView, bool) {
		latestCalls++
		if root != archive {
			t.Fatalf("latest worker received a different archive: %q", root)
		}
		return []insightsarchive.ReportView{{Kind: "daily", PeriodStart: "2026-12-01", PeriodEnd: "2026-12-01",
			HTMLPath: &html, Summary: "verified latest saved report", CreatedAt: "2026-12-01T16:05:00+00:00"}}, true
	}
	owner, selected := mount(options)
	if owner.service != nil || owner.Start() != nil {
		t.Fatal("neutral mount started the built-in owner")
	}
	user, err := identity.New(f.store).Create(ctx, "insights-edition-denied", "private-hash", "Denied", false)
	if err != nil {
		t.Fatal(err)
	}
	denied, err := f.tokens.Issue(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := f.tokens.Authenticate(ctx, f.token)
	if err != nil {
		t.Fatal(err)
	}
	mcp, err := f.tokens.IssueMCPToken(ctx, root.EffectiveUser.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		method, target, token, body string
		status                      int
	}{
		{"GET", target, "", "", 401},
		{"GET", target, denied, "", 403},
		{"GET", target, mcp, "", 403},
		{"GET", path + "?key=bad&summary=true", f.token, "", 400},
		{"GET", path + "?key=" + url.QueryEscape(key) + "&summary=true&summary=false", f.token, "", 400},
		{"GET", path + "?key=" + url.QueryEscape(key), f.token, "", 501},
		{"POST", "/api/v1/insights/run", f.token, `{"period":"day"}`, 501},
		{"DELETE", path, f.token, "", 405},
		{"GET", "/api/v1/library/bundled", f.token, "", 418},
	} {
		status(t, call(t, selected, c.method, c.target, c.body, c.token, nil), c.status)
	}
	if seen != 0 {
		t.Fatal("rejected routes entered worker", seen)
	}
	w = call(t, selected, "GET", target, "", f.token, nil)
	status(t, w, 200)
	if seen != 1 || !strings.Contains(w.Body.String(), "verified installed preview") || strings.Contains(w.Body.String(), "private-completion-id") {
		t.Fatal("mounted route changed the selected projection", seen, w.Body.String())
	}
	status(t, call(t, selected, "GET", latest, "", "", nil), 401)
	status(t, call(t, selected, "GET", latest, "", denied, nil), 403)
	status(t, call(t, selected, "GET", latest, "", mcp, nil), 403)
	status(t, call(t, selected, "GET", latest+"&limit=1", "", f.token, nil), 501)
	status(t, call(t, selected, "GET", latest+"&summaries=false", "", f.token, nil), 400)
	w = call(t, selected, "GET", latest, "", f.token, nil)
	status(t, w, 200)
	if latestCalls != 1 || !strings.Contains(w.Body.String(), "verified latest saved report") || strings.Contains(w.Body.String(), "private-completion-id") {
		t.Fatal("latest route failed attribution, authorization, or data projection", latestCalls, w.Body.String())
	}
	badRevision = true
	status(t, call(t, selected, "GET", target, "", f.token, nil), 501)
	badRevision = false
	decline = true
	status(t, call(t, selected, "GET", target, "", f.token, nil), 501)
	if seen != 3 {
		t.Fatal("unexpected retry after worker declined", seen)
	}
	if !builtinInsightsEditionDisabled {
		options.disableBuiltin = false
		_, fallback := mount(options)
		w = call(t, fallback, "GET", target, "", f.token, nil)
		status(t, w, 200)
		if seen != 4 || !strings.Contains(w.Body.String(), "archived fixture summary") {
			t.Fatal("ordinary fallback lost the legacy summary", seen, w.Body.String())
		}
	}
	if active := os.Getenv("OTTO_TEST_INSIGHTS_ACTIVE_ROOT"); active != "" {
		options.disableBuiltin = true
		options.ReadSavedReport = installedInsightsStatusReader(spa.NewFirstPartyPluginUI(active),
			func(name string) (string, bool) { return "1", name == envInsightsStatusWorker }, t.TempDir())
		options.ReadLatestReports = installedInsightsLatestReader(spa.NewFirstPartyPluginUI(active),
			func(name string) (string, bool) { return "1", name == envInsightsLatestWorker }, t.TempDir())
		_, installed := mount(options)
		w = call(t, installed, "GET", target, "", f.token, nil)
		status(t, w, 200)
		if !strings.Contains(w.Body.String(), "archived fixture summary") || strings.Contains(w.Body.String(), "private-completion-id") {
			t.Fatal("installed pinned worker changed the mounted saved summary", w.Body.String())
		}
		w = call(t, installed, "GET", latest, "", f.token, nil)
		status(t, w, 200)
		if !strings.Contains(w.Body.String(), "archived fixture summary") || strings.Contains(w.Body.String(), "private-completion-id") {
			t.Fatal("installed pinned worker changed the mounted latest summary", w.Body.String())
		}
	}
	for path, body := range artifacts {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != body {
			t.Fatalf("edition changed saved artifact %s: %v", filepath.Base(path), err)
		}
		info, err := os.Lstat(path)
		if err != nil || !info.ModTime().Equal(at) || info.Mode().Perm() != 0600 {
			t.Fatalf("edition changed saved metadata for %s: %v", filepath.Base(path), err)
		}
	}
}
