package daemon

import (
	"net/http"
	"net/http/httptest"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func TestMountedCP21RejectsExpiredPendingAndDecidesOnce(t *testing.T) {
	ctx := t.Context()
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := settings.New(store).Put(ctx, "mcp_health_interval_secs", []byte("0")); err != nil {
		t.Fatal(err)
	}
	options := privateFixtureBootOptions(t)
	options.apiOrigin = "http://127.0.0.1:1"
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	f := &bootFixture{app: app, store: store, options: options}
	reviewer, token := seedAccount(t, f, "cp21-fixture-reviewer", true)
	requester, requesterToken := seedAccount(t, f, "cp21-fixture-requester", false)
	ws, err := workspaces.New(store).Create(ctx, "CP21 approval fixture", t.TempDir(), reviewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	registered := call(t, app.handler, http.MethodPost, "/api/v1/workspaces/"+ws.ID+"/mcp/servers",
		`{"name":"cp21 approval fixture","command":"/fixture/never-execute","enabled":false}`, token, nil)
	if registered.Code != http.StatusOK {
		t.Fatalf("fixture server creation got %d", registered.Code)
	}
	serverID, _ := jsonBody(t, registered)["id"].(string)
	if serverID == "" {
		t.Fatal("missing fixture server ID")
	}
	tool, kind, label := "fixture_read", "ui", "read"
	if err := mcprepo.NewTools(store).UpsertDiscovered(ctx, serverID,
		[]mcp.DiscoveredTool{{Name: tool, RiskLabel: label, InjectionRisk: "low"}}); err != nil {
		t.Fatal(err)
	}
	repo := mcprepo.NewApprovals(store)
	create := func(expires string) mcp.ApprovalRow {
		t.Helper()
		row, err := repo.Create(ctx, mcp.NewApproval{
			WorkspaceID: &ws.ID, Kind: "tool_call", ServerID: &serverID, Tool: &tool,
			Title: "Synthetic saved approval", ArgsRedactedJSON: "{}", RiskLabel: &label,
			RequestedBy: &requester.ID, RequestedByKind: &kind, ExpiresAt: &expires,
		})
		if err != nil || row.Status != "pending" {
			t.Fatal("expected a pending fixture row", err)
		}
		return row
	}
	decide := func(id, actor, input string) *httptest.ResponseRecorder {
		return call(t, app.handler, http.MethodPost, "/api/v1/mcp/approvals/"+id+"/decide", input, actor, nil)
	}
	const approve = `{"approved":true,"note":"fixture approval"}`
	expired := create("2000-01-01T00:00:00Z")
	if w := decide(expired.ID, requesterToken, approve); w.Code != http.StatusForbidden {
		t.Fatalf("requester without MCP Admin reached the decision route: %d", w.Code)
	}
	w := decide(expired.ID, token, approve)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "approval has expired") {
		t.Fatalf("expired pending card got %d %s", w.Code, w.Body.String())
	}
	saved, err := repo.Get(ctx, expired.ID)
	if err != nil || saved.Status != "expired" || saved.DecidedBy != nil || saved.DecidedAt != nil || saved.DecisionNote != nil || saved.ConsumedAt != nil {
		t.Fatal("expiry did not preserve the undecided row", saved, err)
	}
	w = decide(expired.ID, token, approve)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "approval is already expired") {
		t.Fatal("stale submission did not report the terminal status")
	}
	active := create("2099-01-01T00:00:00Z")
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, body := range []string{approve, `{"approved":false,"note":"fixture denial"}`} {
		go func() {
			<-start
			results <- decide(active.ID, token, body)
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.Code == http.StatusConflict {
		first, second = second, first
	}
	if first.Code != http.StatusOK || second.Code != http.StatusConflict {
		t.Fatalf("concurrent CP21 decisions got %d and %d", first.Code, second.Code)
	}
	winner := jsonBody(t, first)
	saved, err = repo.Get(ctx, active.ID)
	if err != nil || winner["id"] != active.ID || winner["status"] != saved.Status || saved.DecidedBy == nil ||
		*saved.DecidedBy != reviewer.ID || saved.DecisionNote == nil || winner["decision_note"] != *saved.DecisionNote || saved.ConsumedAt != nil {
		t.Fatal("the concurrent loser changed the stored decision", saved, err)
	}
}
