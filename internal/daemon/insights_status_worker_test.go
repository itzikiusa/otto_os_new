//go:build !otto_insights_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/insights"
	"otto/internal/spa"
)

func TestInstalledInsightsStatusExactRC19ArchivedPreview(t *testing.T) {
	active := os.Getenv("OTTO_TEST_INSIGHTS_ACTIVE_ROOT")
	if active == "" {
		t.Skip("set OTTO_TEST_INSIGHTS_ACTIVE_ROOT to the attested Insights RC.19 active root")
	}
	plugins := spa.NewFirstPartyPluginUI(active)
	pkg, ok := plugins.ResolveActive("insights")
	if !ok || pkg.Worker.SHA256 != insightsStatusWorkerSHA {
		t.Fatal("attested Insights RC.19 worker unavailable")
	}
	temp := t.TempDir()
	on := func(key string) (string, bool) { return "1", key == envInsightsStatusWorker }
	off := func(string) (string, bool) { return "0", true }
	if installedInsightsStatusReader(plugins, off, temp) != nil {
		t.Fatal("disabled Insights status worker admitted")
	}
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	const key = "daily:20261201_20261201"
	const stem = "daily-20261201_20261201"
	cadence := filepath.Join(dir, "daily")
	if err := os.Mkdir(cadence, 0700); err != nil {
		t.Fatal(err)
	}
	input := "---\r\nname: Fixture private preview\r\n---\r\n" + strings.Repeat("line\n", 100) + "tail"
	at := time.Date(2026, 12, 1, 16, 5, 0, 123456000, time.UTC)
	for rel, content := range map[string]string{
		"daily/report-" + stem + ".html":     "<p>unchanged</p>",
		"daily/summary-" + stem + ".md":      input,
		"daily/metrics-" + stem + ".json":    "{}",
		"daily/completion-" + stem + ".json": `{"complete":true,"run_id":"private-completion-run"}`,
		"index.json":                         `{"series":[{"period_key":"daily:20261201_20261201"}]}`,
	} {
		path := filepath.Join(dir, rel)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	read := installedInsightsStatusReader(plugins, on, temp)
	got, ok := read(context.Background(), dir, key)
	if !ok {
		t.Fatal("real worker declined the regular saved preview")
	}
	want, err := insights.ReportStatusAt(dir, key, true)
	if err != nil || want.Report == nil {
		t.Fatal(want, err)
	}
	raw, e := json.Marshal(got)
	wantRaw, e2 := json.Marshal(want)
	if e != nil || e2 != nil || string(raw) != string(wantRaw) || strings.Contains(string(raw), "private-completion-run") {
		t.Fatal("worker changed preview bytes or disclosed completion state", string(raw), string(wantRaw), e, e2)
	}
}
