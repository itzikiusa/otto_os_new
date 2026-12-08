package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

// These tests exercise only application.handler. They must not compose a second
// usage handler, substitute auth, or provide an available/fake ClickHouse store.
func TestIntegratedUsageMountedStatusConfigAndMethods(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "mounted-usage-root", true)
	for _, tc := range []struct {
		method, path, token string
		code                int
	}{
		{"GET", "/api/v1/usage/status", "", 401},
		{"GET", "/api/v1/usage/status", token, 200},
		{"POST", "/api/v1/usage/status", token, 405},
		{"GET", "/api/v1/usage/config", token, 405},
		{"GET", "/api/v1/usage/unknown", token, 404},
	} {
		label := tc.method + tc.path
		if tc.token != "" {
			label += "/authenticated"
		}
		t.Run(label, func(t *testing.T) { status(t, call(t, f.app.handler, tc.method, tc.path, "", tc.token, nil), tc.code) })
	}
	w := call(t, f.app.handler, "GET", "/api/v1/usage/status", "", token, nil)
	if w.Code != 200 {
		t.Fatalf("mounted status: %d %s", w.Code, w.Body.String())
	}
	v := jsonBody(t, w)
	if v["enabled"] != true || v["available"] != false {
		t.Fatal("source enabled default/private unavailable engine", v)
	}
	head := call(t, f.app.handler, "HEAD", "/api/v1/usage/status", "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "0" {
		t.Fatal("HEAD lost source representation", head.Header(), head.Body.String())
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/usage/config", `{"enabled":false,"retention_days":0,"metrics_interval_secs":1}`, token, nil), 200)
	raw, e := settings.New(f.store).Get(context.Background(), "usage")
	if e != nil {
		t.Fatal(e)
	}
	var cfg map[string]any
	if e = json.Unmarshal(raw, &cfg); e != nil || cfg["enabled"] != false || cfg["retention_days"] != float64(1) || cfg["metrics_interval_secs"] != float64(5) {
		t.Fatal("actual persisted source clamp", string(raw), e)
	}
}

func TestIntegratedUsageMountedCredentialAndGrantOrder(t *testing.T) {
	f := integrated(t, nil)
	ctx := context.Background()
	owner, root := seedAccount(t, f, "mounted-usage-owner", true)
	ws, e := workspaces.New(f.store).Create(ctx, "Mounted usage", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: owner.ID, Kind: sessionmodel.Agent, Provider: "claude", CWD: ws.RootPath, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(f.store)
	agent, _, e := tokens.IssueSessionAPIToken(ctx, owner.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := tokens.IssueMCPToken(ctx, owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := tokens.IssueShareToken(ctx, owner.ID, row.ID, auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	otp, _, _, e := tokens.IssueShareOTPToken(ctx, owner.ID, row.ID, auth.Editor, 3600, nil, "fixture@example.test")
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		token, method, path, body, want string
		code                            int
	}{
		{mcp, "PUT", "/usage/config", "{", "mcp-restricted token", 403},
		{share, "PUT", "/usage/config", "{", "cannot administer Otto", 403},
		{otp, "GET", "/usage/status", "", "email-OTP verification", 403},
		{share, "GET", "/sessions/" + row.ID + "/usage", "", "share token is scoped", 403},
		{agent, "PUT", "/usage/config", "{", "cannot administer Otto", 403},
		{agent, "POST", "/usage/forecast", "{", "Failed to parse", 400},
	} {
		w := call(t, f.app.handler, tc.method, "/api/v1"+tc.path, tc.body, tc.token, nil)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s %d %s; want %d %q", tc.path, w.Code, w.Body.String(), tc.code, tc.want)
		}
	}
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, row.ID); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "POST", "/api/v1/usage/forecast", "{", agent, nil)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Code, w.Body.String())
	}
	member, token := seedAccount(t, f, "mounted-usage-member", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/usage/status", "", token, nil), 403)
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, member.ID, []access.Grant{{Feature: access.Usage, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "GET", "/api/v1/usage/status", "", token, nil)
	status(t, w, 200)
	if jsonBody(t, w)["data_dir"] != "" {
		t.Fatal("nonroot status exposes directory", w.Body.String())
	}
	w = call(t, f.app.handler, "GET", "/api/v1/usage/summary?otto_only=false", "", token, nil)
	status(t, w, 200)
	if jsonBody(t, w)["scope"] != "own" {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/usage/config", "{", token, nil), 403)
	for _, tc := range []struct{ path, want string }{{"/api/v1/sessions/%FF/usage", "Invalid URL: Invalid UTF-8 in `id`"}, {"/api/v1/workspaces/%FF/sessions/usage", "Invalid URL: Invalid UTF-8 in `wid`"}} {
		w = call(t, f.app.handler, "GET", tc.path, "", root, nil)
		if w.Code != 400 || w.Body.String() != tc.want {
			t.Error(w.Code, w.Body.String(), tc.want)
		}
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/sessions/a%2Fb/usage", "", root, nil), 404)
}

func TestIntegratedUsageMountedIngestExtractsBeforeTokenAndIsBearerExempt(t *testing.T) {
	f := integrated(t, nil)
	// Source extracts Json<IngestUsage> before looking at its per-session headers.
	status(t, call(t, f.app.handler, "POST", "/api/v1/ingest/usage", "{", "", nil), 400)
	status(t, call(t, f.app.handler, "POST", "/api/v1/ingest/usage", `{}`, "deliberately-invalid-user-token", nil), 204)
	owner, _ := seedAccount(t, f, "mounted-ingest-owner", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Mounted ingest", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: owner.ID, Kind: sessionmodel.Agent, Provider: "claude", CWD: ws.RootPath})
	if e != nil {
		t.Fatal(e)
	}
	ingest, e := f.app.sessions.MintIngestToken(row.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !f.app.sessions.VerifyIngestToken(row.ID, ingest) {
		t.Fatal("actual owned manager refused minted ingest token")
	}
	for _, secret := range []string{"wrong", ingest} {
		status(t, call(t, f.app.handler, "POST", "/api/v1/ingest/usage", `{"model":"private-model","input_tokens":11}`, "deliberately-invalid-user-token", func(r *http.Request) { r.Header.Set("X-Otto-Session", row.ID); r.Header.Set("X-Otto-Token", secret) }), 204)
	}
	// This private fixture deliberately has no engine;204 is admission semantics,
	// not a claim that an unavailable engine persisted rows.
}
