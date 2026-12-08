package apiclienthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"otto/internal/apiclient"
)

func TestCurlImportWorkerProtocolFakeCredentialGateAndFallback(t *testing.T) {
	const safeCmd = `curl -X POST "https://fixture.test/v1/orders?page=2&limit=10" -H "X-Trace: trace-ok" --json '{"order":{"id":"ord-42"}}'`
	wantNative, err := apiclient.ParseCurl(safeCmd)
	if err != nil {
		t.Fatal(err)
	}

	var seenFrame string
	var calls int
	fakeImporter := NewProtocolCurlImporter(func(_ context.Context, frame []byte) ([]byte, error) {
		calls++
		seenFrame = string(frame)
		var req curlImportWorkerRequest
		if err := json.Unmarshal(frame, &req); err != nil {
			t.Fatalf("worker received invalid frame: %v", err)
		}
		if req.Version != 1 || req.Input.Op != "curl-import" || req.Input.Curl != safeCmd {
			t.Fatalf("unexpected worker request: %+v", req)
		}
		reply, _ := json.Marshal(map[string]any{
			"version": 1,
			"output":  map[string]any{"parsed": wantNative},
		})
		return append(reply, '\n'), nil
	})

	got, err := fakeImporter(context.Background(), safeCmd)
	if err != nil {
		t.Fatalf("expected valid fake curl-import result, err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("expected exactly 1 fake worker call, got %d", calls)
	}
	if !strings.Contains(seenFrame, `"op":"curl-import"`) {
		t.Fatalf("expected curl-import op in frame, got %s", seenFrame)
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(wantNative)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("worker parsed curl mismatch:\ngot:  %s\nwant: %s", gotJSON, wantJSON)
	}

	// Credential-bearing curl inputs MUST decline BEFORE crossing the worker pipe (calls unchanged).
	credCases := []struct {
		name string
		cmd  string
	}{
		{"empty", "   "},
		{"short_u", `curl -u alice:syn-basic-secret https://fixture.test/v1/private`},
		{"long_user_eq", `curl --user=alice:syn-basic-secret https://fixture.test/v1/private`},
		{"clustered_su", `curl -su alice:syn-basic-secret https://fixture.test/v1/private`},
		{"oauth2_bearer", `curl --oauth2-bearer syn-oauth-secret https://fixture.test/v1/private`},
		{"short_cookie", `curl -b "sid=syn-cookie-secret" https://fixture.test/v1/private`},
		{"long_cookie", `curl --cookie="sid=syn-cookie-secret" https://fixture.test/v1/private`},
		{"hdr_authorization", `curl -H "Authorization: Bearer syn-bearer-secret" https://fixture.test/v1/private`},
		{"hdr_x_api_key", `curl -H "X-Api-Key: syn-apikey-secret" https://fixture.test/v1/private`},
		{"hdr_inline_x_auth_token", `curl -HX-Auth-Token:syn-token-secret https://fixture.test/v1/private`},
		{"hdr_cookie", `curl --header="Cookie: sid=syn-cookie-secret" https://fixture.test/v1/private`},
		{"hdr_proxy_auth", `curl -H "Proxy-Authorization: Basic dXNlcjpwYXNz" https://fixture.test/v1/private`},
		{"hdr_file_at", `curl -H @/tmp/auth-headers.txt https://fixture.test/v1/private`},
		{"url_userinfo", `curl https://alice:syn-url-secret@fixture.test/v1/private`},
		{"url_userinfo_percent_failopen", `curl https://alice:100%secret@fixture.test/v1/private`},
		{"url_userinfo_schemeless", `curl alice:syn-url-secret@fixture.test/v1/private`},
		{"url_sensitive_query", `curl "https://fixture.test/v1/private?api_key=syn-query-secret"`},
		{"proxy_short_userinfo", `curl -x http://alice:syn-proxy-secret@proxy.test:8080 https://fixture.test/v1/orders`},
		{"proxy_long_inline_userinfo", `curl --proxy=http://alice:syn-proxy-secret@proxy.test:8080 https://fixture.test/v1/orders`},
		{"config_short", `curl -K ~/.curlrc https://fixture.test/v1/orders`},
		{"config_long", `curl --config=/tmp/creds.cfg https://fixture.test/v1/orders`},
		{"netrc_short_clustered", `curl -sn https://fixture.test/v1/orders`},
		{"netrc_long", `curl --netrc https://fixture.test/v1/orders`},
		{"netrc_file", `curl --netrc-file=/tmp/.netrc https://fixture.test/v1/orders`},
		{"negotiate", `curl --negotiate https://fixture.test/v1/orders`},
		{"ntlm", `curl --ntlm https://fixture.test/v1/orders`},
		{"digest", `curl --digest https://fixture.test/v1/orders`},
		{"cert_passphrase", `curl -E client.pem:syn-cert-pass https://fixture.test/v1/orders`},
		{"proxy_pass", `curl --proxy-pass syn-proxy-pass https://fixture.test/v1/orders`},
		{"cookie_jar", `curl -c /tmp/cookies.txt https://fixture.test/v1/orders`},
		{"variable_flag", `curl --variable=tok=syn-var-secret https://fixture.test/v1/orders`},
		{"data_urlencode_secret_key", `curl --data-urlencode "password=syn-body-secret" https://fixture.test/v1/login`},
		{"data_urlencode_file_at", `curl --data-urlencode "body@/tmp/secret.txt" https://fixture.test/v1/login`},
		{"data_short_secret_key", `curl -d "username=alice&client_secret=syn-body-secret" https://fixture.test/v1/token`},
		{"json_secret_field", `curl --json '{"username":"alice","password":"syn-json-secret"}' https://fixture.test/v1/login`},
		{"form_secret_field", `curl -F "api_key=syn-form-secret" https://fixture.test/v1/upload`},
		{"url_query_secret", `curl --url-query "token=syn-uq-secret" https://fixture.test/v1/orders`},
	}
	for _, tc := range credCases {
		if _, err := fakeImporter(context.Background(), tc.cmd); err == nil {
			t.Fatalf("credential case %s did not decline before worker pipe", tc.name)
		}
	}
	if calls != 1 {
		t.Fatalf("credential-bearing inputs invoked worker exchange unexpectedly: calls=%d want=1", calls)
	}

	// Declined/malformed worker responses must return error for transparent host fallback.
	for _, bad := range []struct {
		name  string
		reply string
	}{
		{"worker_declined_null", `{"version":1,"output":{"parsed":null}}`},
		{"worker_error", `{"version":1,"error":"boom"}`},
		{"wrong_version", `{"version":2,"output":{"parsed":{"method":"GET","url":"https://fixture.test","headers":[],"query":[],"body_mode":"none","body":"","auth":{"type":"none"}}}}`},
		{"invalid_body_mode", `{"version":1,"output":{"parsed":{"method":"GET","url":"https://fixture.test","headers":[],"query":[],"body_mode":"bogus","body":"","auth":{"type":"none"}}}}`},
		{"missing_url", `{"version":1,"output":{"parsed":{"method":"GET","url":"","headers":[],"query":[],"body_mode":"none","body":"","auth":{"type":"none"}}}}`},
		{"malformed_headers", `{"version":1,"output":{"parsed":{"method":"GET","url":"https://fixture.test","headers":["bad"],"query":[],"body_mode":"none","body":"","auth":{"type":"none"}}}}`},
		{"non_array_headers_object", `{"version":1,"output":{"parsed":{"method":"GET","url":"https://fixture.test","headers":{"key":"X-Trace","value":"1"},"query":[],"body_mode":"none","body":"","auth":{"type":"none"}}}}`},
		{"non_array_headers_string", `{"version":1,"output":{"parsed":{"method":"GET","url":"https://fixture.test","headers":"bad","query":[],"body_mode":"none","body":"","auth":{"type":"none"}}}}`},
		{"non_array_query_object", `{"version":1,"output":{"parsed":{"method":"GET","url":"https://fixture.test","headers":[],"query":{"a":"1"},"body_mode":"none","body":"","auth":{"type":"none"}}}}`},
		{"non_array_query_number", `{"version":1,"output":{"parsed":{"method":"GET","url":"https://fixture.test","headers":[],"query":42,"body_mode":"none","body":"","auth":{"type":"none"}}}}`},
		{"malformed_query_element", `{"version":1,"output":{"parsed":{"method":"GET","url":"https://fixture.test","headers":[],"query":[{"key":"a","value":42}],"body_mode":"none","body":"","auth":{"type":"none"}}}}`},
	} {
		imp := NewProtocolCurlImporter(func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(bad.reply + "\n"), nil
		})
		if _, err := imp(context.Background(), safeCmd); err == nil {
			t.Fatalf("expected error on bad worker reply %s", bad.name)
		}
	}

	// Opt-out toggle returns nil (native host fallback).
	if got := NewToggledCurlImporter(false, "/nonexistent", time.Second); got != nil {
		t.Fatal("expected nil curl importer when toggle is disabled")
	}

	// Validated package containment rejects symlink escape & SHA-256 tamper cleanly.
	tamperDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "escape")
	_ = os.WriteFile(outside, []byte("#!/bin/sh\nexit 0\n"), 0o700)
	_ = os.Symlink(outside, filepath.Join(tamperDir, "worker"))
	_ = os.WriteFile(filepath.Join(tamperDir, "otto-plugin.json"), []byte(`{"schema":1,"plugin":"api","worker_protocol":1,"executable":{"file":"worker","sha256":"0000"}}`), 0o600)
	tampered := NewValidatedPackageCurlImporter(tamperDir, time.Second)
	if _, err := tampered(context.Background(), safeCmd); err == nil {
		t.Fatal("expected symlink/tampered package curl importer to decline")
	}
}

func TestCurlImportHTTPContractWorkerOnOffAndFallback(t *testing.T) {
	const safeCmd = `curl -X POST "https://fixture.test/v1/orders?env=stg" -H "X-Trace: trace-ok" --json '{"ok":true}'`
	const credCmd = `curl -H "Authorization: Bearer syn-http-bearer-never-piped" https://fixture.test/v1/private`
	const missingURLCmd = `curl --cacert ca.pem`

	hOff := setupHTTP(t)
	hOn := setupHTTP(t)
	var workerCalls int
	hOn.(*handler).o.CurlImporter = NewProtocolCurlImporter(func(_ context.Context, frame []byte) ([]byte, error) {
		workerCalls++
		var req curlImportWorkerRequest
		if err := json.Unmarshal(frame, &req); err != nil {
			return nil, err
		}
		if strings.Contains(req.Input.Curl, "--cacert") {
			return []byte(`{"version":1,"output":{"parsed":null}}` + "\n"), nil
		}
		parsed, err := apiclient.ParseCurl(req.Input.Curl)
		if err != nil {
			return []byte(`{"version":1,"output":{"parsed":null}}` + "\n"), nil
		}
		reply, _ := json.Marshal(map[string]any{"version": 1, "output": map[string]any{"parsed": parsed}})
		return append(reply, '\n'), nil
	})

	payloadSafe, _ := json.Marshal(map[string]string{"curl": safeCmd})
	wOff := call(hOff, "POST", "/api/v1/api-client/import-curl", "root", string(payloadSafe))
	wOn := call(hOn, "POST", "/api/v1/api-client/import-curl", "root", string(payloadSafe))
	if wOff.Code != http.StatusOK || wOn.Code != http.StatusOK {
		t.Fatalf("expected 200 on safe curl import: off=%d on=%d", wOff.Code, wOn.Code)
	}
	if wOn.Body.String() != wOff.Body.String() {
		t.Fatalf("worker-on vs native-off JSON diverged:\non:  %s\noff: %s", wOn.Body.String(), wOff.Body.String())
	}
	if workerCalls != 1 {
		t.Fatalf("expected 1 worker call for safe curl import, got %d", workerCalls)
	}

	// Credential-bearing curl import succeeds via native host fallback with ZERO worker invocations.
	payloadCred, _ := json.Marshal(map[string]string{"curl": credCmd})
	wCred := call(hOn, "POST", "/api/v1/api-client/import-curl", "root", string(payloadCred))
	if wCred.Code != http.StatusOK {
		t.Fatalf("expected 200 on credential curl import host fallback, got %d", wCred.Code)
	}
	if workerCalls != 1 {
		t.Fatalf("credential curl import unexpectedly called worker: calls=%d", workerCalls)
	}

	// Worker decline ({"parsed":null}) on missing URL falls back to host and preserves exact 400 error.
	payloadMissing, _ := json.Marshal(map[string]string{"curl": missingURLCmd})
	wMissOn := call(hOn, "POST", "/api/v1/api-client/import-curl", "root", string(payloadMissing))
	wMissOff := call(hOff, "POST", "/api/v1/api-client/import-curl", "root", string(payloadMissing))
	if wMissOn.Code != wMissOff.Code || wMissOn.Body.String() != wMissOff.Body.String() {
		t.Fatalf("missing URL fallback mismatch: on=(%d %s) off=(%d %s)", wMissOn.Code, wMissOn.Body.String(), wMissOff.Code, wMissOff.Body.String())
	}
	if workerCalls != 2 {
		t.Fatalf("expected worker attempt then host fallback on missing URL, got calls=%d", workerCalls)
	}

	// Causal malformed-worker rejection: non-array headers/query from worker are rejected
	// and fall back cleanly to native host ParseCurl, while credential input still never crosses pipe.
	var malformedCalls int
	hMalformed := setupHTTP(t)
	hMalformed.(*handler).o.CurlImporter = NewProtocolCurlImporter(func(_ context.Context, frame []byte) ([]byte, error) {
		malformedCalls++
		if strings.Contains(string(frame), "syn-http-bearer-never-piped") {
			t.Fatal("credential secret crossed malformed curl-import worker pipe")
		}
		return []byte(`{"version":1,"output":{"parsed":{"method":"POST","url":"https://fixture.test/v1/orders","headers":{"key":"X-Trace","value":"trace-ok"},"query":"page=1","body_mode":"json","body":"{\"ok\":true}","auth":{"type":"none"}}}}` + "\n"), nil
	})
	wMal := call(hMalformed, "POST", "/api/v1/api-client/import-curl", "root", string(payloadSafe))
	if wMal.Code != http.StatusOK || wMal.Body.String() != wOff.Body.String() || malformedCalls != 1 {
		t.Fatalf("malformed non-array headers/query worker reply did not fall back cleanly: code=%d calls=%d", wMal.Code, malformedCalls)
	}
	wMalCred := call(hMalformed, "POST", "/api/v1/api-client/import-curl", "root", string(payloadCred))
	if wMalCred.Code != http.StatusOK || malformedCalls != 1 {
		t.Fatalf("credential curl input crossed malformed worker pipe: code=%d calls=%d", wMalCred.Code, malformedCalls)
	}
}

func TestInstalledAPIWorkerRealBinaryCurlImportWitness(t *testing.T) {
	versionDir := os.Getenv("OTTO_TEST_API_WORKER_VERSION_DIR")
	if versionDir == "" {
		versionDir = "/private/tmp/otto-api-rc6-focus-repack.abc5978d/generated/active/api/versions/v0.9.6-rc.6"
	}
	if _, err := os.Stat(versionDir); err != nil {
		t.Skip("pinned rc.6 worker versionDir absent:", err)
	}
	t.Setenv("OTTO_TEST_DAEMON_SYNTHETIC_ENV", "syn-curl-env-never-leaks")

	imp := NewValidatedPackageCurlImporter(versionDir, 3*time.Second)
	for _, tc := range []struct {
		name string
		cmd  string
	}{
		{"json_post", `curl -X POST https://fixture.test/v1/orders -H "X-Trace: trace-ok" --json '{"order":{"id":"ord-42"}}'`},
		{"get_query", `curl -G "https://fixture.test/v1/items?a=1&b=2" -H "Accept: application/json"`},
		{"form_urlencoded", `curl --data-urlencode "q=hello world" -H "Content-Type: application/x-www-form-urlencoded" https://fixture.test/v1/search`},
		{"multipart_no_file_read", `curl -F "note=hello" -F "upload=@/etc/passwd" https://fixture.test/v1/upload`},
	} {
		got, err := imp(context.Background(), tc.cmd)
		if err != nil {
			t.Fatalf("real installed worker curl-import %s failed: %v", tc.name, err)
		}
		want, err := apiclient.ParseCurl(tc.cmd)
		if err != nil {
			t.Fatalf("native ParseCurl %s failed: %v", tc.name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("real worker curl-import %s mismatch:\ngot:  %#v\nwant: %#v", tc.name, got, want)
		}
	}

	// Missing URL declines cleanly; credential-bearing declines pre-exec.
	if _, err := imp(context.Background(), `curl --cacert ca.pem`); err == nil {
		t.Fatal("expected real worker decline on missing URL")
	}
	if _, err := imp(context.Background(), `curl -u alice:syn-secret https://fixture.test/v1/private`); err == nil {
		t.Fatal("expected pre-exec decline on credential-bearing curl input")
	}
}
