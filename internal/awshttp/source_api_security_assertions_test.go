package awshttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/awsconsole"
	"otto/internal/identity"
	"strings"
	"testing"
)

func originalHTTPGrantCapability(t *testing.T, f *fixture, feature, capability string) {
	t.Helper()
	if e := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,?,?) ON CONFLICT(user_id,feature) DO UPDATE SET capability=excluded.capability", f.user.ID, feature, capability)
		return e
	}); e != nil {
		t.Fatal(e)
	}
}

// Original source: crates/otto-aws/tests/api.rs::sqs_peek_needs_receive_grant_and_pins_visibility_timeout_to_zero; source case SHA256 0075c0f3e7b05b092c8ebe7990ba049744c94e8d43129462953f66c02ddf0255.
func TestOriginalAWSCase105(t *testing.T) {
	f := setup(t)
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("sqs", "sqs-peek-profile"))
	id := a["id"].(string)
	uri := "/aws/accounts/" + id + "/sqs/queues/peek"
	body := `{"url":"https://sqs.eu-west-1.amazonaws.com/123456789012/orders","max":5,"visibility_timeout":43200}`
	grantUser(t, f, "aws")
	originalHTTPGrantCapability(t, f, "aws_sqs", "edit")
	resourceUser(t, f, id, []string{"discover", "sqs_view", "sqs_send"}, nil)
	f.actor = &f.user
	st, _ := originalHTTPValue(t, f, "POST", uri, body)

	// source-assert: 1
	if st != 403 {
		t.Fatal("send is insufficient for receive")
	}
	received := false
	for _, line := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(line, "PROFILE=sqs-peek-profile") && strings.Contains(line, "receive-message") {
			received = true
		}
	}

	// source-assert: 2
	if received {
		t.Fatal("refused peek reached CLI")
	}
	viewer, e := identity.New(f.store).Create(context.Background(), "sqs-viewer", "x", "viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	f.user = viewer
	f.actor = &f.user
	grantUser(t, f, "aws", "aws_sqs")
	repo := access.NewResourceAccessRepo(f.store)
	policy, e := repo.GetPolicy(context.Background(), access.AWSAccount, id)
	if e != nil {
		t.Fatal(e)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "receiver", SubjectKind: access.SubjectUser, SubjectID: f.user.ID, Effect: access.Allow, Operations: []string{"discover", "sqs_view", "sqs_receive"}, GrantableOperations: []string{}})
	if _, e = repo.PutPolicy(context.Background(), policy, policy.Revision, access.AccessActor{RealUserID: f.root.ID}); e != nil {
		t.Fatal(e)
	}
	st, v := originalHTTPObject(t, f, "POST", uri, body)

	// source-assert: 3
	if st != 200 {
		t.Fatal("receive with global View succeeds")
	}

	// source-assert: 4
	if v["messages"].([]any)[0].(map[string]any)["message_id"] != "m-1" {
		t.Fatal("peek message id")
	}
	line := ""
	for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(l, "PROFILE=sqs-peek-profile") && strings.Contains(l, "receive-message") {
			line = l
		}
	}
	if line == "" {
		t.Fatal("peek did not spawn receive-message")
	}

	// source-assert: 5
	if !strings.Contains(line, "--visibility-timeout 0 ") {
		t.Fatal("peek visibility pinned zero")
	}

	// source-assert: 6
	if strings.Contains(line, "43200") {
		t.Fatal("caller visibility excluded")
	}

}

// Original source: crates/otto-aws/tests/api.rs::new_accounts_are_private_and_guessed_bucket_reads_are_denied; source case SHA256 b5dd500fadca093d655c509384d7df5ece93b9de1d0bfb3f17e824f0bf1fe161.
func TestOriginalAWSCase106(t *testing.T) {
	f := setup(t)
	st, a := originalHTTPBareObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("private", "dev"))

	// source-assert: 1
	if st != 201 {
		t.Fatal("private account created")
	}
	id := a["id"].(string)
	f.actor = &f.user
	st, v := originalHTTPBareValue(t, f, "GET", "/aws/accounts", "")

	// source-assert: 2
	if st != 200 {
		t.Fatal("outsider list status")
	}

	// source-assert: 3
	if len(v.([]any)) != 0 {
		t.Fatal("private account leaked")
	}
	for _, suffix := range []string{"", "/s3/buckets/logs-prod/preview?key=logs/app.log", "/s3/buckets/logs-prod/objects"} {
		st, _ = originalHTTPBareValue(t, f, "GET", "/aws/accounts/"+id+suffix, "")

		// source-assert: 4
		if st != 404 {
			t.Fatal("guessed account path must be hidden")
		}
	}

}

// Original source: crates/otto-aws/tests/api.rs::bucket_allow_and_read_deny_override_account_administrator; source case SHA256 fe2504cf973267f9bde7265902a1ae757d8950405cfd844c7a2d2115bea01dc5.
func TestOriginalAWSCase107(t *testing.T) {
	f := setup(t)
	originalHTTPGrantCapability(t, f, "aws", "admin")
	_, a := originalHTTPBareObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("private", "dev"))
	id := a["id"].(string)
	repo := access.NewResourceAccessRepo(f.store)
	p, e := repo.GetPolicy(context.Background(), access.AWSAccount, id)
	if e != nil {
		t.Fatal(e)
	}
	children := []string{"bucket:logs-prod"}
	for i, r := range []struct {
		effect   access.RuleEffect
		ops      []string
		children *[]string
	}{{access.Allow, []string{"discover"}, nil}, {access.Allow, []string{"s3_list", "s3_read"}, &children}, {access.Deny, []string{"s3_read"}, &children}} {
		p.Rules = append(p.Rules, access.AccessRule{ID: []string{"discover", "bucket-allow", "read-deny"}[i], SubjectKind: access.SubjectUser, SubjectID: f.user.ID, Effect: r.effect, Operations: r.ops, Children: r.children, GrantableOperations: []string{}})
	}
	if _, e = repo.PutPolicy(context.Background(), p, p.Revision, access.AccessActor{RealUserID: f.root.ID}); e != nil {
		t.Fatal(e)
	}
	f.actor = &f.user
	st, v := originalHTTPBareObject(t, f, "GET", "/aws/accounts/"+id+"/s3/buckets", "")

	// source-assert: 1
	if st != 200 {
		t.Fatal("scoped bucket list")
	}

	// source-assert: 2
	if v["buckets"].([]any)[0].(map[string]any)["name"] != "logs-prod" {
		t.Fatal("allowed bucket name")
	}

	// source-assert: 3
	if len(v["buckets"].([]any)) != 1 {
		t.Fatal("other buckets excluded")
	}
	st, _ = originalHTTPBareValue(t, f, "GET", "/aws/accounts/"+id+"/s3/buckets/logs-prod/objects", "")

	// source-assert: 4
	if st != 200 {
		t.Fatal("list operation remains allowed")
	}
	for _, suffix := range []string{"/s3/buckets/other/objects", "/s3/buckets/logs-prod/download?key=logs/app.log", "/s3/buckets/logs-prod/preview?key=logs/app.log", "/metrics?namespace=AWS/EC2&dim_name=InstanceId&dim_value=i-123"} {
		st, _ = originalHTTPBareValue(t, f, "GET", "/aws/accounts/"+id+suffix, "")

		// source-assert: 5
		if st != 403 {
			t.Fatal("deny or missing child operation overrides page admin")
		}
	}

}

// Original source: crates/otto-aws/tests/api.rs::delegated_aws_admin_cannot_attach_or_repoint_ambient_credentials; source case SHA256 c4dc1dc0aebb21591387d7f305f4d487a0e562a88079af4ac1a9f14f2b33d9f4.
func TestOriginalAWSCase108(t *testing.T) {
	f := setup(t)
	originalHTTPGrantCapability(t, f, "aws", "admin")
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("visible", "dev"))
	id := a["id"].(string)
	resourceUser(t, f, id, []string{"discover", "configure"}, nil)
	f.actor = &f.user
	for _, patch := range []string{`{"profile":"hidden-admin"}`, `{"role_arn":"arn:aws:iam::123456789012:role/Hidden"}`, `{"endpoint_url":"https://hidden.example"}`, `{"auth_mode":"access_keys","access_key_id":"x","secret_access_key":"y"}`} {
		st, _ := originalHTTPValue(t, f, "PATCH", "/aws/accounts/"+id, patch)

		// source-assert: 1
		if st != 403 {
			t.Fatal("delegated credential mutation denied")
		}
	}
	st, _ := originalHTTPValue(t, f, "POST", "/aws/accounts", originalHTTPProfile("alias", "hidden-admin"))

	// source-assert: 2
	if st != 403 {
		t.Fatal("delegated attach denied")
	}
	st, v := originalHTTPObject(t, f, "PATCH", "/aws/accounts/"+id, originalHTTPProfile("renamed", "dev"))

	// source-assert: 3
	if st != 200 {
		t.Fatal("presentation update allowed")
	}

	// source-assert: 4
	if v["name"] != "renamed" {
		t.Fatal("presentation name exact")
	}

}

// Original source: crates/otto-aws/tests/api.rs::aws_parent_page_is_required_and_discovery_redacts_configuration; source case SHA256 8e514a36d5e1c222f65f47dd2c389a76cc34bfbcf68f86e53f9b39e737853bf5.
func TestOriginalAWSCase109(t *testing.T) {
	f := setup(t)
	grantUser(t, f, "aws_s3")
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("visible", "dev"))
	id := a["id"].(string)
	resourceUser(t, f, id, []string{"discover", "s3_list", "s3_read"}, nil)
	f.actor = &f.user
	st, _ := originalHTTPValue(t, f, "GET", "/aws/accounts/"+id+"/s3/buckets/logs-prod/objects", "")

	// source-assert: 1
	if st != 404 {
		t.Fatal("parent page is mandatory")
	}
	grantUser(t, f, "aws")
	st, a = originalHTTPObject(t, f, "GET", "/aws/accounts/"+id, "")

	// source-assert: 2
	if st != 200 {
		t.Fatal("visible account status")
	}

	// source-assert: 3
	if a["profile"] != nil {
		t.Fatal("profile redacted")
	}

	// source-assert: 4
	if a["identity"] != nil {
		t.Fatal("identity redacted")
	}

	// source-assert: 5
	if a["permissions"] != nil {
		t.Fatal("permissions redacted")
	}
	_, list := originalHTTPValue(t, f, "GET", "/aws/accounts", "")

	// source-assert: 6
	if list.([]any)[0].(map[string]any)["profile"] != nil {
		t.Fatal("list profile redacted")
	}
	st, probe := originalHTTPObject(t, f, "POST", "/aws/accounts/"+id+"/test", "")

	// source-assert: 7
	if st != 200 {
		t.Fatal("allowed test status")
	}

	// source-assert: 8
	if probe["identity"] != nil {
		t.Fatal("probe identity redacted")
	}

	// source-assert: 9
	if probe["message"] != "Connection succeeded" {
		t.Fatal("probe presentation")
	}

}

// The Rust source API tests mount api_router directly without otto-server's
// feature middleware. This helper calls only the matched route implementation;
// production ServeHTTP and its security tests always retain the combined gates.
func originalHTTPBareValue(t *testing.T, f *fixture, method, path, body string) (int, any) {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	matched := false
	for _, rt := range awsconsole.Endpoints() {
		params, ok := awsconsole.Match(rt.Pattern, r.URL.EscapedPath())
		if ok && rt.Method == method {
			a, e := f.h.o.Resolve(r)
			if e != nil {
				t.Fatal(e)
			}
			f.h.operations[rt.Operation](w, r, a, params)
			matched = true
			break
		}
	}
	if !matched {
		t.Fatal("missing raw source route", method, path)
	}
	if w.Body.Len() == 0 {
		return w.Code, nil
	}
	var v any
	d := json.NewDecoder(strings.NewReader(w.Body.String()))
	d.UseNumber()
	if e := d.Decode(&v); e != nil {
		return w.Code, w.Body.String()
	}
	return w.Code, v
}
func originalHTTPBareObject(t *testing.T, f *fixture, method, path, body string) (int, map[string]any) {
	t.Helper()
	st, v := originalHTTPBareValue(t, f, method, path, body)
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatal("expected bare-route object", st, v)
	}
	return st, m
}
