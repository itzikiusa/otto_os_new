package awshttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"testing"
)

func originalHTTPValue(t *testing.T, f *fixture, method, path, body string) (int, any) {
	t.Helper()
	w := f.call(method, path, body)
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
func originalHTTPObject(t *testing.T, f *fixture, method, path, body string) (int, map[string]any) {
	t.Helper()
	code, v := originalHTTPValue(t, f, method, path, body)
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatal("expected JSON object", method, path, code, v)
	}
	return code, m
}
func originalHTTPProfile(name, profile string) string {
	b, _ := json.Marshal(map[string]any{"name": name, "auth_mode": "profile", "profile": profile, "region": "eu-west-1", "environment": "prod", "color": "#f00"})
	return string(b)
}
func originalHTTPCalls(t *testing.T, f *fixture) string {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	if os.IsNotExist(e) {
		return ""
	}
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func originalHTTPHas(m map[string]any, key string) bool { _, ok := m[key]; return ok }

// Original source: crates/otto-aws/tests/api.rs::status_sees_the_fake_binary; source case SHA256 7350b9a18a18c0807d1f7a07e975fcbde5ff902aa1ffcce514a446a47171da61.
func TestOriginalAWSCase095(t *testing.T) {
	f := setup(t)
	st, v := originalHTTPObject(t, f, "GET", "/aws/status", "")

	// source-assert: 1
	if st != 200 {
		t.Fatal("AWS status field")
	}

	// source-assert: 2
	if v["installed"] != true {
		t.Fatal("AWS status field")
	}

	// source-assert: 3
	if v["version"] != "2.17.0" {
		t.Fatal("AWS status field")
	}

	// source-assert: 4
	if v["install"].(map[string]any)["state"] != "idle" {
		t.Fatal("AWS status field")
	}

	// source-assert: 5
	if v["install"].(map[string]any)["tool"] != "aws" {
		t.Fatal("AWS status field")
	}
	st, v = originalHTTPObject(t, f, "GET", "/aws/regions", "")

	// source-assert: 6
	if st != 200 {
		t.Fatal("regions status")
	}

	// source-assert: 7
	if len(v["regions"].([]any)) < 30 {
		t.Fatal("region list count")
	}

}

// Original source: crates/otto-aws/tests/api.rs::profile_account_crud_and_test; source case SHA256 70e038a3edf5f676e54db23385fd950a1fb6e1e8c9ec30bd1b394971ef03295b.
func TestOriginalAWSCase096(t *testing.T) {
	f := setup(t)
	st, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("prod", "prod-sso"))

	// source-assert: 1
	if st != 201 {
		t.Fatal("create status")
	}
	id := a["id"].(string)

	// source-assert: 2
	if a["auth_mode"] != "profile" {
		t.Fatal("created profile field")
	}

	// source-assert: 3
	if a["profile"] != "prod-sso" {
		t.Fatal("created profile field")
	}

	// source-assert: 4
	if a["environment"] != "prod" {
		t.Fatal("created profile field")
	}

	// source-assert: 5
	if a["color"] != "#f00" {
		t.Fatal("created profile field")
	}

	// source-assert: 6
	if a["identity"].(map[string]any)["account"] != "123456789012" {
		t.Fatal("created profile field")
	}

	// source-assert: 7
	if a["created_by"] != f.root.ID {
		t.Fatal("created profile field")
	}
	st, list := originalHTTPValue(t, f, "GET", "/aws/accounts", "")

	// source-assert: 8
	if st != 200 {
		t.Fatal("list status")
	}

	// source-assert: 9
	if len(list.([]any)) != 1 {
		t.Fatal("account list count")
	}
	st, upd := originalHTTPObject(t, f, "PATCH", "/aws/accounts/"+id, `{"name":"prod2","region":"us-west-2"}`)

	// source-assert: 10
	if st != 200 {
		t.Fatal("partial patch field")
	}

	// source-assert: 11
	if upd["name"] != "prod2" {
		t.Fatal("partial patch field")
	}

	// source-assert: 12
	if upd["region"] != "us-west-2" {
		t.Fatal("partial patch field")
	}

	// source-assert: 13
	if upd["profile"] != "prod-sso" {
		t.Fatal("partial patch field")
	}
	st, v := originalHTTPObject(t, f, "POST", "/aws/accounts/"+id+"/test", "")

	// source-assert: 14
	if st != 200 {
		t.Fatal("test response")
	}

	// source-assert: 15
	if v["ok"] != true {
		t.Fatal("test response")
	}

	// source-assert: 16
	if v["login_required"] != false {
		t.Fatal("test response")
	}

	// source-assert: 17
	if v["identity"].(map[string]any)["arn"] != "arn:aws:sts::123456789012:assumed-role/Dev/otto" {
		t.Fatal("test response")
	}
	matched := false
	for _, line := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(line, "PROFILE=prod-sso REGION=us-west-2") && strings.Contains(line, "ARGS=sts get-caller-identity --output json") {
			matched = true
		}
	}

	// source-assert: 18
	if !matched {
		t.Fatal("profile/region/argv injection")
	}
	st, _ = originalHTTPValue(t, f, "DELETE", "/aws/accounts/"+id, "")

	// source-assert: 19
	if st != 204 {
		t.Fatal("delete status")
	}
	st, _ = originalHTTPValue(t, f, "GET", "/aws/accounts/"+id, "")

	// source-assert: 20
	if st != 404 {
		t.Fatal("deleted account lookup")
	}

}

// Original source: crates/otto-aws/tests/api.rs::access_keys_account_keeps_secret_in_keychain_and_injects_env; source case SHA256 5309d08fd0330367c31be12c4b91b0ee0437d47b1df514f9aa34430d46742887.
func TestOriginalAWSCase097(t *testing.T) {
	f := setup(t)
	st, a := originalHTTPObject(t, f, "POST", "/aws/accounts", `{"name":"keys","auth_mode":"access_keys","region":"us-east-1","access_key_id":"AKIAIOSFODNN7EXAMPLE","secret_access_key":"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY","session_token":"FQoGZXIvYXdzTOKEN"}`)

	// source-assert: 1
	if st != 201 {
		t.Fatal("keys create status")
	}
	id := a["id"].(string)

	// source-assert: 2
	if a["access_key_id"] != "AKIAIOSFODNN7EXAMPLE" {
		t.Fatal("access key ID")
	}
	b, e := json.Marshal(a)
	if e != nil {
		t.Fatal(e)
	}
	text := string(b)

	// source-assert: 3
	if strings.Contains(text, "wJalrXUtnFEMI") {
		t.Fatal("secret in DTO")
	}

	// source-assert: 4
	if strings.Contains(text, "FQoGZXIvYXdzTOKEN") {
		t.Fatal("session token in DTO")
	}

	// source-assert: 5
	if originalHTTPHas(a, "secret_ref") {
		t.Fatal("opaque reference in DTO")
	}
	secret := secrets.NewFileStore(f.dir)
	stored, ok, e := secret.Get("aws-" + id)
	if e != nil || !ok {
		t.Fatal("secret missing", e)
	}
	var sv map[string]any
	if e = json.Unmarshal([]byte(stored), &sv); e != nil {
		t.Fatal(e)
	}

	// source-assert: 6
	if sv["secret_access_key"] != "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY" {
		t.Fatal("stored secret")
	}

	// source-assert: 7
	if sv["session_token"] != "FQoGZXIvYXdzTOKEN" {
		t.Fatal("stored token")
	}
	var ref *string
	var params string
	if e = f.store.Reader.QueryRowContext(context.Background(), "SELECT secret_ref, params_json FROM aws_accounts WHERE id = ?", id).Scan(&ref, &params); e != nil {
		t.Fatal(e)
	}

	// source-assert: 8
	if ref == nil || *ref != "aws-"+id {
		t.Fatal("database secret reference")
	}

	// source-assert: 9
	if strings.Contains(params, "wJalrXUtnFEMI") {
		t.Fatal("secret in DB params")
	}
	matched := false
	for _, line := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(line, "PROFILE=<unset> REGION=us-east-1 AKID=AKIAIOSFODNN7EXAMPLE SECRET=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY TOKEN=FQoGZXIvYXdzTOKEN") {
			matched = true
		}
	}

	// source-assert: 10
	if !matched {
		t.Fatal("key-mode environment")
	}
	st, _ = originalHTTPValue(t, f, "PATCH", "/aws/accounts/"+id, `{"session_token":""}`)

	// source-assert: 11
	if st != 200 {
		t.Fatal("token clear status")
	}
	stored, ok, e = secret.Get("aws-" + id)
	if e != nil || !ok {
		t.Fatal(e)
	}
	sv = nil
	if e = json.Unmarshal([]byte(stored), &sv); e != nil {
		t.Fatal(e)
	}

	// source-assert: 12
	if sv["secret_access_key"] != "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY" {
		t.Fatal("patch lost secret")
	}

	// source-assert: 13
	if originalHTTPHas(sv, "session_token") {
		t.Fatal("empty token not removed")
	}
	st, _ = originalHTTPValue(t, f, "DELETE", "/aws/accounts/"+id, "")

	// source-assert: 14
	if st != 204 {
		t.Fatal("keys delete status")
	}
	_, ok, e = secret.Get("aws-" + id)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 15
	if ok {
		t.Fatal("deleted secret remains")
	}

}

// Original source: crates/otto-aws/tests/api.rs::test_reports_login_required_on_expired_sso_and_login_needs_profile_mode; source case SHA256 c47c108d202a872684835840eedf63b49bfd1c68be7b5a5b4087fa3b93cfd46b.
func TestOriginalAWSCase098(t *testing.T) {
	f := setup(t)
	st, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("exp", "expired"))

	// source-assert: 1
	if st != 201 {
		t.Fatal("expired account must save")
	}

	// source-assert: 2
	if originalHTTPHas(a, "identity") {
		t.Fatal("failed probe identity should be absent")
	}
	id := a["id"].(string)
	st, v := originalHTTPObject(t, f, "POST", "/aws/accounts/"+id+"/test", "")

	// source-assert: 3
	if st != 200 {
		t.Fatal("test HTTP status")
	}

	// source-assert: 4
	if v["ok"] != false {
		t.Fatal("expired test marked OK")
	}

	// source-assert: 5
	if v["login_required"] != true {
		t.Fatal("login requirement missing")
	}

	// source-assert: 6
	if !strings.HasPrefix(v["message"].(string), "login required:") {
		t.Fatal("login message prefix")
	}
	st, k := originalHTTPObject(t, f, "POST", "/aws/accounts", `{"name":"k","auth_mode":"access_keys","access_key_id":"AKIAX","secret_access_key":"s"}`)

	// source-assert: 7
	if st != 201 {
		t.Fatal("keys account create")
	}
	kid := k["id"].(string)
	st, _ = originalHTTPValue(t, f, "POST", "/aws/accounts/"+kid+"/login", `{"workspace_id":"ws"}`)

	// source-assert: 8
	if st != 400 {
		t.Fatal("keys SSO login must fail")
	}

}

// Original source: crates/otto-aws/tests/api.rs::validation_errors_are_400; source case SHA256 db8f2f6ecb0512e552fc6f93d7c0edf1cf388e56b55a0714897d705da534b379.
func TestOriginalAWSCase099(t *testing.T) {
	f := setup(t)
	for _, body := range []string{`{"name":"x","auth_mode":"profile"}`, `{"name":"x","auth_mode":"access_keys","access_key_id":"AKIAX"}`, `{"auth_mode":"profile","profile":"p"}`, `{"name":"x","profile":"p"}`} {
		st, v := originalHTTPObject(t, f, "POST", "/aws/accounts", body)

		// source-assert: 1
		if st != 400 {
			t.Fatal("invalid create status")
		}

		// source-assert: 2
		if v["code"] != "invalid" {
			t.Fatal("invalid problem code")
		}
	}
	st, _ := originalHTTPValue(t, f, "GET", "/aws/accounts/nope", "")

	// source-assert: 3
	if st != 404 {
		t.Fatal("unknown account lookup")
	}

}

// Original source: crates/otto-aws/tests/api.rs::permissions_probe_classifies_and_caches; source case SHA256 6b677b2aab39c2a6fd178fcb0db4cb5940556cfc006f2b81040556da1a6593f7.
func TestOriginalAWSCase100(t *testing.T) {
	f := setup(t)
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("perm", "perm-profile"))
	id := a["id"].(string)
	st, p := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/permissions", "")

	// source-assert: 1
	if st != 200 {
		t.Fatal("permissions HTTP status")
	}
	services := p["services"].(map[string]any)

	// source-assert: 2
	if services["s3"] != "allowed" {
		t.Fatal("permission probe classification")
	}

	// source-assert: 3
	if services["sqs"] != "allowed" {
		t.Fatal("permission probe classification")
	}

	// source-assert: 4
	if services["ec2"] != "denied" {
		t.Fatal("permission probe classification")
	}

	// source-assert: 5
	if services["athena"] != "allowed" {
		t.Fatal("permission probe classification")
	}

	// source-assert: 6
	if services["eks"] != "allowed" {
		t.Fatal("permission probe classification")
	}

	// source-assert: 7
	if services["rds"] != "allowed" {
		t.Fatal("permission probe classification")
	}

	// source-assert: 8
	if p["login_required"] != false {
		t.Fatal("spurious login required")
	}

	// source-assert: 9
	if p["identity"].(map[string]any)["account"] != "123456789012" {
		t.Fatal("permission identity")
	}
	probes := func() int {
		n := 0
		for _, line := range strings.Split(originalHTTPCalls(t, f), "\n") {
			if strings.Contains(line, "PROFILE=perm-profile") && strings.Contains(line, "ARGS=s3api list-buckets") {
				n++
			}
		}
		return n
	}

	// source-assert: 10
	if probes() != 1 {
		t.Fatal("first permission probe count")
	}
	st, p2 := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/permissions", "")

	// source-assert: 11
	if st != 200 {
		t.Fatal("cached permission status")
	}

	// source-assert: 12
	if p2["checked_at"] != p["checked_at"] {
		t.Fatal("cached timestamp changed")
	}

	// source-assert: 13
	if probes() != 1 {
		t.Fatal("cache repeated CLI probe")
	}
	st, _ = originalHTTPValue(t, f, "GET", "/aws/accounts/"+id+"/permissions?refresh=true", "")

	// source-assert: 14
	if st != 200 {
		t.Fatal("refresh status")
	}

	// source-assert: 15
	if probes() != 2 {
		t.Fatal("refresh did not probe")
	}
	_, a2 := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id, "")

	// source-assert: 16
	if a2["permissions"].(map[string]any)["services"].(map[string]any)["ec2"] != "denied" {
		t.Fatal("cached permissions missing in account DTO")
	}

}
