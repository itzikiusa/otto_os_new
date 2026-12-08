//go:build !otto_aws_console_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/events"
	"otto/internal/workspaces"
)

func TestIntegratedAWSAccountsAuthenticationAndMethods(t *testing.T) {
	f := integratedAWS(t)
	_, token := seedAccount(t, f, "aws-compose-root", true)
	const path = "/api/v1/aws/accounts"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	w := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, w, 200)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal("expected real empty account repository", w.Body.String())
	}
	w = call(t, f.app.handler, "HEAD", path, "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD returned body", w.Body.String())
	}
	w = call(t, f.app.handler, "PUT", path, `{}`, token, nil)
	status(t, w, 405)
	if !strings.Contains(w.Header().Get("Allow"), "GET") || !strings.Contains(w.Header().Get("Allow"), "POST") {
		t.Fatal(w.Header())
	}
	status(t, call(t, f.app.handler, "GET", path+"/absent", "", token, nil), 404)
}

func TestIntegratedAWSProfileCRUDPolicyEventsAndAudit(t *testing.T) {
	f := integratedAWS(t)
	root, token := seedAccount(t, f, "aws-crud-root", true)
	other, otherToken := seedAccount(t, f, "aws-crud-other", false)
	if err := f.app.grants.SetGrants(context.Background(), other.ID, []access.Grant{{Feature: access.Aws, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	sub := f.app.eventBus.Subscribe()
	defer sub.Close()
	const path = "/api/v1/aws/accounts"
	status(t, call(t, f.app.handler, "POST", path, `{"name":"invalid"}`, token, nil), 400)
	w := call(t, f.app.handler, "POST", path, `{"name":" Isolated profile ","auth_mode":"profile","profile":"isolated-fixture","region":"eu-west-1"}`, token, nil)
	status(t, w, 201)
	value := jsonBody(t, w)
	id := value["id"].(string)
	if value["name"] != "Isolated profile" || value["auth_mode"] != "profile" || value["profile"] != "isolated-fixture" {
		t.Fatal(value)
	}
	if strings.Contains(w.Body.String(), "secret_ref") {
		t.Fatal("internal secret reference escaped", w.Body.String())
	}
	awaitAWSUpdate(t, sub, id, false)
	var createdBy string
	if err := f.store.Reader.QueryRow("SELECT created_by FROM aws_accounts WHERE id=?", id).Scan(&createdBy); err != nil || createdBy != root.ID {
		t.Fatal(createdBy, err)
	}
	status(t, call(t, f.app.handler, "GET", path+"/"+id, "", otherToken, nil), 404)
	status(t, call(t, f.app.handler, "PATCH", path+"/"+id, `{"name":"stolen"}`, otherToken, nil), 404)
	w = call(t, f.app.handler, "GET", path, "", otherToken, nil)
	status(t, w, 200)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal("nonowner discovered private account", w.Body.String())
	}
	w = call(t, f.app.handler, "PATCH", path+"/"+id, `{"name":"Updated fixture","region":"us-west-2"}`, token, nil)
	status(t, w, 200)
	if value := jsonBody(t, w); value["name"] != "Updated fixture" || value["region"] != "us-west-2" {
		t.Fatal(value)
	}
	awaitAWSUpdate(t, sub, id, false)
	status(t, call(t, f.app.handler, "DELETE", path+"/"+id, "", otherToken, nil), 404)
	status(t, call(t, f.app.handler, "DELETE", path+"/"+id, "", token, nil), 204)
	awaitAWSUpdate(t, sub, id, true)
	status(t, call(t, f.app.handler, "GET", path+"/"+id, "", token, nil), 404)
	entries, err := audit.New(f.store).List(context.Background(), audit.AuditLogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	// Source account CRUD emits events and initializes access policy, but does
	// not invent aws.account.* audit actions. Cloud actions have their own audits.
	for _, entry := range entries {
		if strings.HasPrefix(entry.Action, "aws.") {
			t.Fatal("unexpected source account CRUD audit", entry.Action)
		}
		if entry.Detail != nil && !json.Valid(*entry.Detail) {
			t.Fatal("invalid persisted audit detail")
		}
	}
}
func awaitAWSUpdate(t *testing.T, sub *events.Subscription, id string, deleted bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		event, err := sub.Recv(ctx)
		if err != nil {
			t.Fatal("missing actual AWS bus event", err)
		}
		if e, ok := event.(events.AwsAccountUpdated); ok {
			if e.AccountID != id || e.Deleted != deleted {
				t.Fatal("incorrect AWS bus event", e)
			}
			return
		}
	}
}

func TestIntegratedAWSManagedAuthorityAndPrivateDiscovery(t *testing.T) {
	f := integratedAWS(t)
	root, token := seedAccount(t, f, "aws-authority-root", true)
	w := call(t, f.app.handler, "GET", "/api/v1/aws/status", "", token, nil)
	status(t, w, 200)
	if jsonBody(t, w)["installed"] != false {
		t.Fatal("fixture binary unexpectedly installed", w.Body.String())
	}
	w = call(t, f.app.handler, "GET", "/api/v1/aws/discover", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "isolated-fixture") {
		t.Fatal("real private profile file not composed", w.Body.String())
	}
	repo := auth.New(f.store)
	mcp, err := repo.IssueMCPToken(context.Background(), root.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	w = call(t, f.app.handler, "GET", "/api/v1/aws/accounts", "", mcp, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Body.String())
	}
	workspace, err := workspaces.New(f.store).Create(context.Background(), "AWS authority", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES ('aws-read-only-agent',?,'agent','claude','AWS policy','exited',?,?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{"read_only":true}')`, workspace.ID, workspace.RootPath, root.ID); err != nil {
		t.Fatal(err)
	}
	managed, _, err := repo.IssueSessionAPIToken(context.Background(), root.ID, "aws-read-only-agent")
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/aws/accounts", "", managed, nil), 200)
	const body = `{"name":"must not attach","auth_mode":"profile","profile":"isolated-fixture"}`
	w = call(t, f.app.handler, "POST", "/api/v1/aws/accounts", body, managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal("daemon managedWrite guard bypassed", w.Body.String())
	}
	if _, err = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":false}' WHERE id='aws-read-only-agent'`); err != nil {
		t.Fatal(err)
	}
	w = call(t, f.app.handler, "POST", "/api/v1/aws/accounts", body, managed, nil)
	status(t, w, 403)
	var count int
	if err = f.store.Reader.QueryRow("SELECT count(*) FROM aws_accounts").Scan(&count); err != nil || count != 0 {
		t.Fatal("managed root token attached cloud authority", count, err)
	}
}

func TestIntegratedAWSConstructorFailureAndOwnedShutdown(t *testing.T) {
	f := integratedAWS(t)
	options := f.options
	// The installer is constructed first. Missing actual secrets makes the real
	// Service constructor fail; compose must unwind the owned installer safely.
	options.Secrets = nil
	runtime, err := composeAWS(context.Background(), f.store, auth.New(f.store), f.app.eventBus, authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.sessions, options, nil)
	if err == nil || runtime == nil || runtime.installer == nil || runtime.service != nil {
		t.Fatal("expected actual service constructor failure after installer construction", runtime, err)
	}
	runtime.Close()
	runtime.Close()
	if err := runtime.installer.Close(); err != nil {
		t.Fatal("failed constructor installer did not close idempotently", err)
	}
	if _, err := composeAWS(context.Background(), f.store, auth.New(f.store), f.app.eventBus, authRoutePolicy{}, nil, f.options, nil); err == nil {
		t.Fatal("missing actual manager accepted")
	}
	// Application owns AWS before its manager/bus; it borrows the Store. After
	// actual shutdown the service must reject new background work before any
	// binary/profile lookup, and the real SQLite store must remain usable.
	f.app.Close()
	f.app.Close()
	_, err = f.app.aws.service.StartS3Download(context.Background(), aws.AccountRow{}, "fixture", aws.S3DownloadToRequest{})
	if err == nil || !strings.Contains(err.Error(), "AWS service is closed") {
		t.Fatal("AWS service survived application shutdown", err)
	}
	if err := f.app.aws.installer.Close(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := f.store.Reader.QueryRow("SELECT count(*) FROM aws_accounts").Scan(&count); err != nil {
		t.Fatal("application closed borrowed store", err)
	}
}
