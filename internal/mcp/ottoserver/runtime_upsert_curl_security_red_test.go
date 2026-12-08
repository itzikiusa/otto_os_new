package ottoserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/apiclient"
	"otto/internal/mcp/selfcall"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
)

func TestRuntimeCurlUpsertSecretPreviewDigestAndApprovedPayload(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "api_upsert_request")
	ctx := context.Background()
	const first = "synthetic-curl-pass-one"
	const second = "synthetic-curl-pass-two"
	const headerSecret = "synthetic-header-key"
	const querySecret = "synthetic-query-token"
	const bodySecret = "synthetic-body-pass"
	var saves int
	var savedPassword string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/requests"):
			saves++
			var request map[string]any
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			auth, _ := request["auth"].(map[string]any)
			savedPassword, _ = auth["password"].(string)
			io.WriteString(w, `{"id":"request-fixture"}`)
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/requests/request-fixture"):
			io.WriteString(w, `{"id":"request-fixture","auth":{"password":"***"}}`)
		default:
			t.Errorf("unexpected upsert execution %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cache, err := selfcall.New(ctx, selfcall.Options{Store: f.store, Auth: f.authority})
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	executor, err := selfcall.NewExecutor(selfcall.ExecutorOptions{Cache: cache, Client: server.Client(), BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	f.runtime.options.SelfCalls = executor
	args := func(password string) any {
		t.Helper()
		curl := "curl --user fixture:" + password + " -H 'X-Api-Key: " + headerSecret + "' -H 'Content-Type: application/json' --data '{\"password\":\"" + bodySecret + "\"}' 'https://example.invalid/path?access_token=" + querySecret + "'"
		return object("workspace_id", sourceWS, "name", "Fixture", "curl", curl)
	}
	invokeIntent := func(password string, dry bool) any {
		t.Helper()
		v, e := f.runtime.Invoke(ctx, f.managed, "otto.api_upsert_request", args(password), dry, nil)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	pending := invokeIntent(first, false)
	envelope(t, pending, nil, "pending_approval", false)
	id := field(pending, "approval_id").(string)
	dry := invokeIntent(first, true)
	// Inspect persisted actual approval/audit fields, including dry-run preview.
	var approvalArgs string
	if err := f.store.Reader.QueryRow(`SELECT args_redacted_json FROM mcp_approvals WHERE id=?`, id).Scan(&approvalArgs); err != nil {
		t.Fatal(err)
	}
	var auditArgs string
	if err := f.store.Reader.QueryRow(`SELECT group_concat(args_redacted_json,' ') FROM mcp_call_log WHERE tool='otto.api_upsert_request'`).Scan(&auditArgs); err != nil {
		t.Fatal(err)
	}
	dryRaw, _ := orderedjson.Marshal(dry)
	preview := approvalArgs + auditArgs + string(dryRaw)
	for _, secret := range []string{first, headerSecret, querySecret, bodySecret} {
		if strings.Contains(preview, secret) {
			t.Errorf("secret exposed in actual approval/audit/preview: %s", secret)
		}
	}
	if !strings.Contains(preview, "example.invalid") {
		t.Error("approval lost request destination")
	}
	approval, err := mcprepo.NewApprovals(f.store).Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := apiclient.ParseCurl("curl --user fixture:" + first + " https://example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Auth.(map[string]any)["password"] != first {
		t.Fatal("pure parser precondition")
	}
	if _, err := mcprepo.NewApprovals(f.store).Decide(ctx, approval.ID, true, "u", nil); err != nil {
		t.Fatal(err)
	}
	changed := invokeIntent(second, false)
	envelope(t, changed, nil, "pending_approval", false)
	if field(changed, "approval_id") == id || saves != 0 {
		t.Fatal("changed secret reused approved digest or executed")
	}
	allowed := invokeIntent(first, false)
	envelope(t, allowed, nil, "allowed", true)
	if saves != 1 || savedPassword != first {
		t.Fatalf("approval masked execution input or executed twice: saves=%d passwordPreserved=%t", saves, savedPassword == first)
	}
	// Invalid cURL is data only; neither its error nor existing audit rows may
	// disclose the credential even when no URL was supplied.
	invalid, e := f.runtime.Invoke(ctx, f.managed, "otto.api_upsert_request", object("workspace_id", sourceWS, "name", "Invalid", "curl", "curl --user fixture:"+first), false, nil)
	raw, _ := orderedjson.Marshal(invalid)
	if strings.Contains(string(raw), first) || (e != nil && strings.Contains(e.Error(), first)) {
		t.Fatal("invalid curl error leaked password")
	}
}
