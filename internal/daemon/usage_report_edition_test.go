//go:build otto_usage_report_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/identity"
	"otto/internal/spa"
	"otto/internal/usage"
	"otto/internal/usage/reportmodel"
)

func TestUsageReportPluginOnlyMountedWorkerAndRefusal(t *testing.T) {
	f := newUsageHostFixture(t)
	denied, err := identity.New(f.store).Create(f.ctx, "no-usage-edition", "fixture", "Private", false)
	if err != nil {
		t.Fatal(err)
	}
	token, err := f.tokens.Issue(f.ctx, denied.ID)
	if err != nil {
		t.Fatal(err)
	}

	group := reportmodel.DayModelRow{Day: "2026-10-31", Provider: "claude", Model: "private", Events: 1, InputTokens: 12, TotalTokens: 12, CostUSD: 0.5}
	row := reportmodel.SessionUsage{SessionID: f.session.ID, WorkspaceID: f.session.WorkspaceID, Provider: "claude", Model: "private", Events: 1, InputTokens: 12, TotalTokens: 12, CostUSD: 0.5, LastActive: "2026-10-31 08:09:10.000"}
	const (
		emptyArchive int32 = iota
		ineligibleGroup
		unverifiedSelection
		verifiedSelection
	)
	var mode, scans, calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		query := string(raw)
		grouped := strings.Contains(query, "GROUP BY event_date, provider, model")
		if !grouped && !strings.Contains(query, "GROUP BY session_id") {
			return
		}
		scans.Add(1)
		if !strings.Contains(query, "event_date >= today() - 6") || !strings.Contains(query, "workspace_id != 'external'") {
			t.Error("host lost its report filters", query)
		}
		if mode.Load() == emptyArchive {
			return
		}
		if grouped {
			cell := group
			if mode.Load() == ineligibleGroup {
				cell.InputTokens, cell.TotalTokens, cell.CostUSD = 0, 0, 0
			}
			if err := json.NewEncoder(w).Encode(cell); err != nil {
				t.Error(err)
			}
			return
		}
		if err := json.NewEncoder(w).Encode(row); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(peer.Close)
	f.opts.Engine = usage.EngineOptions{
		Locate:     func(*string) (string, error) { return "private-http-peer", nil },
		ClickHouse: usage.ClickHouseOptions{Starter: usageHostPeerStarter{peer.URL, &usageHostPeerProcess{}}},
	}
	on := func(key string) (string, bool) { return "1", key == envUsageReportWorker }
	unverified := installedUsageReportRollup(spa.NewFirstPartyPluginUI(t.TempDir()), on, t.TempDir())
	if unverified == nil {
		t.Fatal("unverified selection control did not configure a reader")
	}
	root := os.Getenv("OTTO_TEST_USAGE_ACTIVE_ROOT")
	var verified usage.ReportRollupFunc
	if root != "" {
		packages := spa.NewFirstPartyPluginUI(root)
		a, ok := packages.ResolveActive("usage")
		if !ok || a.Worker.SHA256 != usageReportWorkerSHA {
			t.Fatal("exact Usage RC.19 worker is missing")
		}
		verified = installedUsageReportRollup(packages, on, t.TempDir())
		if verified == nil {
			t.Fatal("verified Usage reader was not configured")
		}
	}
	f.opts.Engine.ReportRollup = func(ctx context.Context, groups []reportmodel.DayModelRow, include bool) (usage.ReportProjection, bool) {
		calls.Add(1)
		if len(groups) != 1 || groups[0] != group || !include {
			t.Errorf("unexpected projected rows or options: %v, %t", groups, include)
		}
		if mode.Load() == unverifiedSelection {
			return unverified(ctx, groups, include)
		}
		return verified(ctx, groups, include)
	}
	runtime := f.compose(t)
	if err := runtime.engine.WaitReady(f.ctx); err != nil {
		t.Fatal(err)
	}
	h := dispatchUsage(http.NotFoundHandler(), runtime)
	const path = "/api/v1/usage/report?days=7&otto_only=true&sessions_limit=1&include=daily_models"
	for _, tc := range []struct {
		path, token string
		status      int
	}{{path, "", 401}, {path, token, 403}, {path + "&days=x", f.token, 400}} {
		w := usageHostRequest(h, "GET", tc.path, "", tc.token)
		if w.Code != tc.status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if scans.Load() != 0 || calls.Load() != 0 {
		t.Fatal("rejected request queried or invoked the worker", scans.Load(), calls.Load())
	}
	empty := usageHostRequest(h, "GET", path, "", f.token)
	var report reportmodel.UsageReport
	if empty.Code != 200 || json.Unmarshal(empty.Body.Bytes(), &report) != nil || report.Days != 7 || report.DailyModels == nil || len(report.DailyModels) != 0 || report.Sessions == nil || len(report.Sessions) != 0 || calls.Load() != 0 {
		t.Fatal("empty report changed or started the worker", empty.Code, empty.Body.String(), calls.Load())
	}
	for _, tc := range []struct{ mode, workerCalls int32 }{{ineligibleGroup, 0}, {unverifiedSelection, 1}} {
		mode.Store(tc.mode)
		w := usageHostRequest(h, "GET", path, "", f.token)
		if w.Code != 501 || !strings.Contains(w.Body.String(), `"code":"feature_disabled"`) ||
			strings.Contains(w.Body.String(), f.session.ID) || calls.Load() != tc.workerCalls {
			t.Fatal("unqualified calculation did not fail closed", tc, w.Code, w.Body.String(), calls.Load())
		}
	}
	if scans.Load() != 6 {
		t.Fatal("report fetched rows again on refusal", scans.Load())
	}
	if w := usageHostRequest(h, "GET", "/api/v1/usage/summary?days=7", "", f.token); w.Code != 200 || !strings.Contains(w.Body.String(), `"total_tokens":12`) {
		t.Fatal("shared summary calculation was disabled", w.Code, w.Body.String())
	}
	t.Run("verified-worker", func(t *testing.T) {
		if verified == nil {
			t.Skip("set OTTO_TEST_USAGE_ACTIVE_ROOT to the attested RC.19 package")
		}
		mode.Store(verifiedSelection)
		w := usageHostRequest(h, "GET", path, "", f.token)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil || report.Totals.TotalTokens != 12 ||
			len(report.Monthly) != 1 || len(report.DailyModels) != 1 || len(report.Sessions) != 1 || report.Sessions[0].SessionID != f.session.ID || calls.Load() != 2 {
			t.Fatalf("verified report response %d (calls %d): %s", w.Code, calls.Load(), w.Body.String())
		}
	})
}
