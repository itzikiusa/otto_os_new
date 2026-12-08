//go:build !otto_insights_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/insights"
	"otto/internal/spa"
)

func TestHomeLatestReportsExactRC19ArchiveWorker(t *testing.T) {
	active := os.Getenv("OTTO_TEST_HOME_ACTIVE_ROOT")
	if active == "" {
		active = os.Getenv("OTTO_TEST_INSIGHTS_ACTIVE_ROOT")
	}
	if active == "" {
		t.Skip("set OTTO_TEST_HOME_ACTIVE_ROOT to the verified Home and Insights selection")
	}
	plugins := spa.NewFirstPartyPluginUI(active)
	home, ok := plugins.ResolveActive("home")
	if !ok || home.Worker.Path != "" {
		t.Fatal("Home must be the installed UI-only package")
	}
	selected, ok := plugins.ResolveActive("insights")
	if !ok || selected.Worker.SHA256 != insightsStatusWorkerSHA {
		t.Fatal("attested Insights RC.19 worker unavailable")
	}
	tmp := t.TempDir()
	on := func(key string) (string, bool) { return "1", key == envInsightsLatestWorker }
	off := func(string) (string, bool) { return "0", true }
	if installedInsightsLatestReader(plugins, off, tmp) != nil {
		t.Fatal("disabled Home projection admitted")
	}
	worker := installedInsightsLatestReader(plugins, on, tmp)
	if worker == nil {
		t.Fatal("attested latest reader not configured")
	}
	native := newInsightsHostFixture(t)
	// Give both branches the exact same saved archive, without changing
	// production profile resolution or starting a background Insights owner.
	dir := native.owner.service.Directory()
	opts := native.options
	var accepted int
	opts.ReadLatestReports = func(ctx context.Context, root string) ([]insights.ReportView, bool) {
		rows, ok := worker(ctx, root)
		if ok {
			accepted++
		}
		return rows, ok
	}
	runtime, err := composeInsights(context.Background(), native.base.store, native.base.tokens, native.policy,
		native.manager, native.base.bus, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	if runtime.service.Directory() != dir {
		t.Fatal("comparison selected a different archive")
	}
	stamp := time.Date(2026, 10, 11, 0, 0, 0, 123456000, time.UTC)
	for _, name := range []string{"daily", "weekly", "monthly"} {
		cadence := filepath.Join(dir, name)
		if err := os.MkdirAll(cadence, 0700); err != nil {
			t.Fatal(err)
		}
		stem := name + "-20261001_20261010"
		for relative, body := range map[string]string{
			"report-" + stem + ".html":  "<p>saved HTML</p>\r\n",
			"summary-" + stem + ".md":   "---\r\nname: private synthetic\r\n---\r\nLatest " + name,
			"metrics-" + stem + ".json": "{}",
		} {
			path := filepath.Join(cadence, relative)
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
	}
	const path = "/api/v1/insights/reports?latest=true&summaries=true"
	want := usageHostRequest(native.h, "GET", path, "", native.base.token)
	got := usageHostRequest(runtime, "GET", path, "", native.base.token)
	var rows []json.RawMessage
	if accepted != 1 || got.Code != 200 || want.Code != 200 || got.Body.String() != want.Body.String() ||
		json.Unmarshal(got.Body.Bytes(), &rows) != nil || len(rows) != 3 {
		t.Fatal("ordinary Home data did not match verified worker output", got.Code, want.Code, got.Body.String())
	}
	actual, ok := worker(context.Background(), dir)
	if raw, err := json.Marshal(actual); !ok || err != nil || string(raw) != got.Body.String() {
		t.Fatal("ordinary Home data did not match independently attributed worker", ok, err, string(raw))
	}
}
