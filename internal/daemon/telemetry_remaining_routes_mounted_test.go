package daemon

import (
	"context"
	"net/http"
	"otto/internal/telemetry"
	"otto/internal/telemetrycollector"
	"regexp"
	"strings"
	"testing"
)

// Real mounted dispatch decisions, with a supported GET method and no bearer:
// no successful operation is authorized. The immutable vectors are not a router.
// Query and resource sentinels must never become canonical metadata. These
// controls must fail when SelectedRoute is removed from a winning family.
func TestMountedRemainingRouteFamiliesPublishCanonicalServerSpans(t *testing.T) {
	f := integrated(t, nil)
	if err := f.app.telemetry.service.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	service, err := telemetrycollector.New(f.app.usage.engine, t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.app.telemetry.service = service
	if f.app.runs == nil {
		t.Fatal("actual Run owner missing")
	}
	f.app.runs.admission.Lock()
	dormant := !f.app.runs.started && !f.app.runs.closed
	f.app.runs.admission.Unlock()
	if !dormant {
		t.Fatal("direct handler fixture must retain its dormant Run owner")
	}
	const trace = "fedcba9876543210fedcba9876543210"
	const parent = "fedcba9876543210"
	placeholder := regexp.MustCompile(`\{[^}]+\}`)
	for _, tc := range []struct{ name, canonical string }{
		{"sftp", "/api/v1/connections/{id}/sftp/list"},
		{"database", "/api/v1/connections/{id}/db/query"},
		{"transfers", "/api/v1/db/transfers/{job_id}"},
		{"canvas", "/api/v1/canvas/scenes"},
		{"agent-packets", "/api/v1/workspaces/{wid}/agents/{sid}/context-packet/preview"},
		{"review", "/api/v1/pr-review-comments/{cid}/approve"},
		{"improve", "/api/v1/workspaces/{id}/self-improvement"},
		{"memory", "/api/v1/workspaces/{ws}/memories"},
		{"workbench", "/api/v1/workspaces/{ws}/workbench/docs"},
		{"finding-agents", "/api/v1/findings/{id}/fix"},
		{"user-administration", "/api/v1/users/{id}/grants"},
		{"proof", "/api/v1/workspaces/{id}/proof-packs"},
		{"brokers", "/api/v1/workspaces/{wid}/brokers/clusters"},
		{"handover", "/api/v1/sessions/{id}/handover"},
		{"transcripts", "/api/v1/sessions/{id}/transcript"},
		{"aws", "/api/v1/aws/install"},
		{"database-changes", "/api/v1/database-changes/{id}"},
		{"issues", "/api/v1/issue/accounts"},
		{"vault", "/api/v1/workspaces/{ws}/vault/vaults/{id}/note"},
		{"vault-docs", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/runs"},
		{"backup", "/api/v1/settings/export"},
		{"access", "/api/v1/access/groups/{id}"},
		{"usage", "/api/v1/sessions/{id}/usage"},
		{"notifications", "/api/v1/notifications"},
		{"assistant", "/api/v1/assistant/threads/{id}"},
		{"personal-agents", "/api/v1/personal-agents/{id}"},
		{"scheduled", "/api/v1/scheduled-tasks/{id}"},
		{"goal", "/api/v1/goal-loops/{id}"},
		{"product", "/api/v1/product/versions/{vid}/publish"},
		{"projects", "/api/v1/projects/{id}"},
		{"provider-update", "/api/v1/workspaces/{id}/providers/update"},
		{"orchestrator", "/api/v1/workspaces/{id}/orchestrate"},
		{"orchestrator-execute", "/api/v1/workspaces/{id}/orchestrate/execute"},
		{"workflows", "/api/v1/workflows/{id}"},
		{"swarm", "/api/v1/swarm/swarms/{sid}"},
		{"swarm-public", "/api/v1/webhooks/swarm/{workspace_id}/{swarm_id}"},
		{"workgraph", "/api/v1/workspaces/{wid}/workgraph/summary"},
		{"mission", "/api/v1/mission-views/{id}"},
		{"run", "/api/v1/runs/{id}"},
		{"run-webhook", "/api/v1/webhooks/{workspace_id}/run"},
		{"channels", "/api/v1/workspaces/{id}/integrations"},
		{"channels-public", "/api/v1/webhooks/{workspace_id}"},
		{"api-client", "/api/v1/workspaces/{wid}/api-client/requests/summaries"},
		{"api-secure-all", "/api/v1/workspaces/{wid}/api-client/secure-all"},
		{"api-postman", "/api/v1/workspaces/{wid}/api-client/postman/sync"},
		{"api-grpc", "/api/v1/workspaces/{wid}/api-client/grpc/describe"},
		{"api-oauth", "/api/v1/workspaces/{wid}/api-client/oauth2/authorize"},
		{"snips", "/api/v1/snips/{id}/image"},
		{"provider-accounts", "/api/v1/auth/provider-accounts/{id}/status"},
		{"bundled-skills", "/api/v1/library/bundled/{name}"},
		{"skill-review", "/api/v1/skill-reviews/{id}"},
		{"insights", "/api/v1/insights/runs/{id}/cancel"},
		{"repository-directory", "/api/v1/git/repos/directory"},
		{"repository-resolve", "/api/v1/git/repos/resolve"},
		{"workspace-search", "/api/v1/workspaces/{id}/search"},
		{"activity-summary", "/api/v1/workspaces/{wid}/activity/summary"},
		{"activity-trail", "/api/v1/workspaces/{wid}/sessions/{sid}/trail"},
		{"activity-tasks", "/api/v1/workspaces/{wid}/sessions/{sid}/tasks"},
		{"share-secrets", "/api/v1/admin/secrets/status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := placeholder.ReplaceAllString(tc.canonical, "private-selector-value") + "?private-query=not-a-route"
			before := service.Status().Queued
			w := call(t, f.app.handler, "GET", path, "", "", func(r *http.Request) { r.Header.Set("traceparent", "00-"+trace+"-"+parent+"-01") })
			if tc.name == "run" || tc.name == "run-webhook" {
				const dormantRunBody = `{"code":"upstream","message":"upstream: Run With Otto service not running"}`
				if w.Code != 503 || w.Body.String() != dormantRunBody {
					t.Fatalf("dormant actual Run owner changed: status=%d body=%q", w.Code, w.Body.String())
				}
			} else if w.Code < 400 || w.Code >= 500 {
				t.Fatalf("unauthenticated fixture unexpectedly ran or failed internally: status=%d", w.Code)
			}
			if got := w.Header().Get("x-otto-route"); got != tc.canonical {
				t.Fatalf("actual selected template=%q want=%q", got, tc.canonical)
			}
			header := w.Header().Get("traceparent")
			parts := strings.Split(header, "-")
			if len(parts) != 4 || parts[1] != trace || parts[2] == parent || !telemetry.ValidID(parts[2], 16) {
				t.Fatalf("actual server child propagation missing: %q", header)
			}
			if service.Status().Queued != before+1 {
				t.Fatalf("actual request must queue exactly one server span: %d -> %d", before, service.Status().Queued)
			}
			if strings.Contains(w.Header().Get("x-otto-route"), "private-") {
				t.Fatal("request identifier/query leaked into route")
			}
		})
	}
	// The rejected original fixture method must remain rejected by production.
	invalid := telemetry.NewSpanRecord("http.ottoqualify.fixture", "server", 0)
	invalid.Kind = "server"
	invalid.Attributes["http.request.method"] = "OTTOQUALIFY"
	if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), "http.request.method") {
		t.Fatalf("original seven-method allowlist accepted synthetic method: %v", err)
	}
	beforeRejected := service.Status()
	if service.TryRecord(invalid) {
		t.Fatal("invalid synthetic-method record was admitted")
	}
	afterRejected := service.Status()
	if afterRejected.Queued != beforeRejected.Queued || afterRejected.Dropped != beforeRejected.Dropped+1 {
		t.Fatalf("invalid method must be dropped once without queue growth: before=%+v after=%+v", beforeRejected, afterRejected)
	}

}
