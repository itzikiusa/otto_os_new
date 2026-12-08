package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/usage"
)

type usageBreakdownTransport func(*http.Request) (*http.Response, error)

func (f usageBreakdownTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestIntegratedUsageMountedRetainedFeatureBreakdown(t *testing.T) {
	const (
		workspace = "usage-breakdown-workspace"
		liveID    = "usage-breakdown-live"
		deletedID = "usage-breakdown-deleted"
	)
	var scans atomic.Int32
	transport := usageBreakdownTransport(func(r *http.Request) (*http.Response, error) {
		query, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		_ = r.Body.Close()
		var body strings.Builder
		sql := string(query)
		if strings.HasPrefix(sql, "SELECT session_id,") && strings.Contains(sql, "GROUP BY session_id") {
			scans.Add(1)
			rows := []usage.SessionTotals{
				{SessionID: liveID, WorkspaceID: workspace, Provider: "claude", Model: "fixture", Events: 1, TotalTokens: 7},
			}
			if !strings.Contains(sql, "session_id IN") {
				rows = append(rows, usage.SessionTotals{SessionID: deletedID, WorkspaceID: workspace,
					Provider: "claude", Model: "fixture", Events: 1, TotalTokens: 40})
				if !strings.Contains(sql, "workspace_id != 'external'") {
					rows = append(rows, usage.SessionTotals{SessionID: "usage-breakdown-external", WorkspaceID: "external",
						Provider: "claude", Model: "fixture", Events: 1, TotalTokens: 11})
				}
			}
			for _, row := range rows {
				if err := json.NewEncoder(&body).Encode(row); err != nil {
					return nil, err
				}
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body.String()))}, nil
	})
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Usage = privateUsageAdapters(o.Home)
		o.Usage.Engine.Locate = func(*string) (string, error) { return "usage-breakdown-fixture", nil }
		o.Usage.Engine.ClickHouse = usage.ClickHouseOptions{
			Starter: usageHostPeerStarter{"http://127.0.0.1:1", &usageHostPeerProcess{}},
			HTTP:    &http.Client{Transport: transport},
		}
	})
	rootCtx := context.Background()
	ctx, cancel := context.WithTimeout(rootCtx, 5*time.Second)
	defer cancel()
	if err := f.app.usage.engine.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	_, root := seedAccount(t, f, "usage-breakdown-root", true)
	member, viewer := seedAccount(t, f, "usage-breakdown-member", false)
	if _, err := f.store.Writer.ExecContext(rootCtx, `INSERT INTO workspaces(id,name,root_path,created_at)
		VALUES (?, 'Usage breakdown', '/fixture/usage', '2026-01-01T00:00:00Z')`, workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.ExecContext(rootCtx, `INSERT INTO sessions
		(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at)
		VALUES (?,?,'agent','claude','Fixture','exited','/fixture/usage',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		liveID, workspace, member.ID); err != nil {
		t.Fatal(err)
	}
	const machine = "/api/v1/usage/summary?days=30&otto_only=false"
	const ottoOnly = "/api/v1/usage/summary?days=30&otto_only=true"
	status(t, call(t, f.app.handler, "GET", machine, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, "GET", machine, "", viewer, nil), http.StatusForbidden)
	if got := scans.Load(); got != 0 {
		t.Fatalf("denied Usage requests queried retained rows: %d", got)
	}
	assert := func(path, token, scope string, want map[string]uint64) {
		t.Helper()
		w := call(t, f.app.handler, http.MethodGet, path, "", token, nil)
		status(t, w, http.StatusOK)
		var summary usage.UsageSummary
		if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil || summary.Scope != scope {
			t.Fatalf("usage summary scope=%q err=%v", summary.Scope, err)
		}
		got := map[string]uint64{}
		for _, row := range summary.ByKind {
			got[row.Feature] = row.TotalTokens
		}
		if len(summary.ByKind) != len(want) || !reflect.DeepEqual(got, want) {
			t.Fatalf("retained Usage feature totals=%v, want %v", got, want)
		}
	}
	assert(machine, root, "all", map[string]uint64{"agent": 7, "deleted": 40, "external": 11})
	assert(ottoOnly, root, "all", map[string]uint64{"agent": 7, "deleted": 40})
	if err := f.app.grants.SetGrants(rootCtx, member.ID, []access.Grant{{Feature: access.Usage, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	assert(machine, viewer, "own", map[string]uint64{"agent": 7})
}
