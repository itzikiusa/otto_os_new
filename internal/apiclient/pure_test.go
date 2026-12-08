package apiclient

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Private fixtures port source rest.rs::tests; no request is executed.
func TestCurlSourceFixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/curl.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Input string
		Want        map[string]any
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			got, err := ParseCurl(c.Input)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(got)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			for k, want := range c.Want {
				if !reflect.DeepEqual(m[k], want) {
					t.Errorf("%s got %#v want %#v", k, m[k], want)
				}
			}
		})
	}
	if _, err := ParseCurl("curl --cacert ca.pem"); err == nil || err.Error() != "no URL found in curl command" {
		t.Fatal(err)
	}
}
func TestVariablesSourceSemantics(t *testing.T) {
	vars := map[string]any{"base": "{{host}}/api", "host": "https://fixture.test", "n": 2, "empty": nil, "$timestamp": "owned", "a": "{{b}}", "b": "{{c}}", "c": "{{d}}", "d": "done"}
	if got := Substitute("{{base}}/{{n}}/{{empty}}/{{unknown}}/{{$timestamp}}", vars); got != "https://fixture.test/api/2//{{unknown}}/owned" {
		t.Fatal(got)
	}
	if got := Substitute("{{a}}", vars); got != "{{d}}" {
		t.Fatal(got)
	}
	for _, key := range []string{"$guid", "$randomUUID", "$timestamp", "$isoTimestamp", "$randomInt"} {
		if got := Substitute("{{"+key+"}}", nil); strings.Contains(got, "{{") || got == "" {
			t.Fatal(got)
		}
	}
	if err := CheckOverrideVars(map[string]any{"x": "{{secret}}"}); err == nil || err.Error() != "vars override 'x' must not contain '{{' (no nested substitution)" {
		t.Fatal(err)
	}
	MergeStringVars(vars, map[string]string{"keep": "yes"})
	if !reflect.DeepEqual(vars, map[string]any{"keep": "yes"}) {
		t.Fatal(vars)
	}
}
func TestJSONPathSourceSubset(t *testing.T) {
	var root any
	_ = json.Unmarshal([]byte(`{"data":{"odd key":[null,{"n":7}],"0":"zero"}}`), &root)
	for _, p := range []string{"$.data['odd key'][1].n", "..data[odd key][1].n."} {
		v, ok := JSONPath(root, p)
		if !ok || v != float64(7) {
			t.Fatalf("%s: %v %v", p, v, ok)
		}
	}
	for _, p := range []string{"data['odd key'][-1]", "data.missing", "data[0]", "data['odd key'][9]"} {
		if _, ok := JSONPath(root, p); ok {
			t.Fatal(p)
		}
	}
	if v, ok := JSONPath(root, "data.0"); !ok || v != "zero" {
		t.Fatal(v, ok)
	}
	if v, ok := JSONPath(root, "data['odd key'][0]"); !ok || v != nil {
		t.Fatal(v, ok)
	}
	if v, ok := JSONPath(root, ""); !ok || !reflect.DeepEqual(v, root) {
		t.Fatal(v, ok)
	}
}
func TestAssertionsSourceOperatorsAndDescriptions(t *testing.T) {
	matcher := realAssertionMatcher(t)
	status := uint16(200)
	o := StepOutcome{Status: &status, DurationMS: 42, Body: map[string]any{"token": "xyz", "n": float64(7), "tags": []any{"a", "b"}, "nil": nil}, BodyText: "hello world", Headers: []any{map[string]any{"key": "X-Test", "value": "a"}, map[string]any{"key": "x-test", "value": "b"}}}
	cases := []struct {
		Kind, Op, Path string
		Value          any
		Pass           bool
	}{
		{"status", "eq", "", "200", true}, {"duration_ms", "lt", "", 1000, true}, {"json_path", "gte", "n", "7", true},
		{"json_path", "contains", "tags", "b", true}, {"json_path", "ne", "missing", 0, false}, {"json_path", "not_exists", "missing", nil, true},
		{"json_path", "exists", "nil", nil, true}, {"header", "eq", "x-test", "a, b", true}, {"header", "ne", "absent", "x", false},
		{"body_text", "matches", "", "^hello", true}, {"body_text", "matches", "", "[", false}, {"body_text", "contains", "", "world", true},
		{"json_path", "eq", "n", 7, true}, {"status", "unknown", "", 200, false}, {"bad", "eq", "", nil, false},
		{"body_text", "matches", "", strings.Repeat("x", 1001), false},
	}
	for _, c := range cases {
		a := map[string]any{"kind": c.Kind, "op": c.Op, "path": c.Path, "value": c.Value}
		r, err := EvalAssertionWithMatcher(context.Background(), matcher, a, o)
		if err != nil {
			t.Fatal(err)
		}
		if r.Passed != c.Pass {
			t.Errorf("%+v → %+v", c, r)
		}
	}
	r := EvalAssertion(map[string]any{"kind": "status", "op": "lt", "value": 400}, o)
	if r.Desc != "Status code is less than 400: got 200" {
		t.Fatal(r)
	}
	o.Status = nil
	r = EvalAssertion(map[string]any{"kind": "status", "value": 200}, o)
	if r.Passed || r.Desc != "Status code equals 200: no response" {
		t.Fatal(r)
	}
}
func TestWireDefaultsAndOptionality(t *testing.T) {
	var q ExecuteRequest
	if err := json.Unmarshal([]byte(`{"method":"GET","url":"https://fixture.test"}`), &q); err != nil {
		t.Fatal(err)
	}
	if q.BodyMode != "none" || q.Headers != nil || q.TimeoutMS != nil || q.ConfirmNewHost {
		t.Fatal(q)
	}
	for _, raw := range []string{`{"url":"x"}`, `{"method":"GET","url":null}`, `{"method":"GET","url":"x","timeout_ms":-1}`, `{"method":"GET","url":"x","follow_redirects":null}`} {
		var v ExecuteRequest
		err := json.Unmarshal([]byte(raw), &v)
		if strings.Contains(raw, "follow_redirects") {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil {
			t.Fatal(raw)
		}
	}
	b, err := json.Marshal(Response{Headers: []any{}, Trace: []TraceStep{}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["body_id"]; ok {
		t.Fatal(m)
	}
	if m["content_type"] != nil || !reflect.DeepEqual(m["trace"], []any{}) {
		t.Fatal(m)
	}
}
func TestOpenAPIActualExport(t *testing.T) {
	reqs := []Request{{Name: "Create", Method: "POST", URL: "https://fixture.test/v1/items?ignored=1", Headers: []any{map[string]any{"key": "Authorization", "value": "DO-NOT-EXPORT"}, map[string]any{"key": "X-Trace", "value": "ok"}}, Query: []any{map[string]any{"key": "q", "value": "one"}}, BodyMode: "json", Body: `{"n":1}`, Auth: map[string]any{"token": "DO-NOT-EXPORT"}, Extras: map[string]any{"docs_md": "docs", "settings": map[string]any{"tls_verify": false}, "scripts": map[string]any{"pre": "DO-NOT-EXPORT"}, "graphql_variables": "{}"}}, {Name: "Invalid", Method: "CONNECT", URL: "https://fixture.test/skip"}}
	doc := CollectionToOpenAPI(Collection{Name: "Fixture"}, reqs)
	b, _ := json.Marshal(doc)
	if strings.Contains(string(b), "DO-NOT-EXPORT") || strings.Contains(string(b), "/skip") {
		t.Fatal(string(b))
	}
	paths := doc["paths"].(map[string]any)
	op := paths["/v1/items"].(map[string]any)["post"].(map[string]any)
	if op["operationId"] != "post_v1_items" || op["description"] != "docs" || len(op["parameters"].([]any)) != 2 || op["x-otto-graphql-variables"] != "{}" {
		t.Fatal(op)
	}
}

func TestSourceMalformedPercentAndRegexUnicode(t *testing.T) {
	matcher := realAssertionMatcher(t)
	for _, c := range []struct{ Input, Want string }{{"%2Z", "%2Z"}, {"%FF%FE", "��"}, {"a+b%20c", "a b c"}} {
		if got := PercentDecode(c.Input); got != c.Want {
			t.Errorf("decode %q got %q want %q", c.Input, got, c.Want)
		}
	}
	for _, c := range []struct {
		Pattern, Input string
		Want           bool
	}{{`^\w+$`, "日本語", true}, {`^\d+$`, "١٢", true}, {`^\s$`, "\u2003", true}, {`(?x)^ a \s+ b $`, "a b", true}, {`^[a-z&&[^aeiou]]+$`, "bcdf", true}, {`^[a-z&&[^aeiou]]+$`, "a", false}} {
		r, err := EvalAssertionWithMatcher(context.Background(), matcher, map[string]any{"kind": "body_text", "op": "matches", "value": c.Pattern}, StepOutcome{BodyText: c.Input})
		if err != nil {
			t.Fatal(err)
		}
		if r.Passed != c.Want {
			t.Errorf("pattern %q input %q: %+v", c.Pattern, c.Input, r)
		}
	}
}

func TestWireSourceCaseAndDuplicateKnownFields(t *testing.T) {
	var req ExecuteRequest
	if err := json.Unmarshal([]byte(`{"method":"GET","Method":"DELETE","url":"https://fixture.test","Unknown":{"method":"ignored"}}`), &req); err != nil || req.Method != "GET" {
		t.Fatal(req, err)
	}
	if err := json.Unmarshal([]byte(`{"method":"GET","method":"DELETE","url":"https://fixture.test"}`), &req); err == nil {
		t.Fatal("duplicate known field accepted")
	}
	if err := json.Unmarshal([]byte(`{"method":"GET","url":"https://fixture.test","headers":null}`), &req); err != nil {
		t.Fatal(err)
	}
}

func TestDomainWireDatesUseChronoUTCSerialization(t *testing.T) {
	var collection Collection
	raw := `{"id":"c","workspace_id":"w","name":"N","parent_id":null,"position":0,"created_at":"2026-01-01T03:04:05+02:00"}`
	if err := json.Unmarshal([]byte(raw), &collection); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(collection)
	if !strings.Contains(string(encoded), `"created_at":"2026-01-01T01:04:05Z"`) {
		t.Fatal(string(encoded))
	}
	if err := json.Unmarshal([]byte(strings.Replace(raw, "2026-01-01T03:04:05+02:00", "invalid", 1)), &collection); err == nil {
		t.Fatal("invalid chrono date accepted")
	}
}

func TestJSONValueCoercionKeepsSourceNumbersAndHTML(t *testing.T) {
	var q ExecuteRequest
	if err := json.Unmarshal([]byte(`{"method":"GET","url":"https://fixture.test","vars":{"n":9007199254740993,"object":{"x":"<&>"},"float":1e3}}`), &q); err != nil {
		t.Fatal(err)
	}
	v := q.Vars.(map[string]any)
	if got := Substitute("{{n}}/{{object}}/{{float}}", v); got != `9007199254740993/{"x":"<&>"}/1000.0` {
		t.Fatal(got)
	}
}

func TestJSONCoercionDoesNotMutateInput(t *testing.T) {
	input := map[string]any{"nested": []any{json.Number("1e3")}}
	before := input["nested"].([]any)[0]
	if got := jsonText(input); got != `{"nested":[1000.0]}` {
		t.Fatal(got)
	}
	if got := input["nested"].([]any)[0]; got != before {
		t.Fatal("coercion changed caller-owned value", before, got)
	}
}

func TestOpenAPIExampleRetainsSourceNumberKinds(t *testing.T) {
	doc := CollectionToOpenAPI(Collection{Name: "N"}, []Request{{Method: "POST", URL: "https://fixture.test/items", BodyMode: "json", Body: `{"n":9007199254740993,"f":1e3}`}})
	op := doc["paths"].(map[string]any)["/items"].(map[string]any)["post"].(map[string]any)
	example := op["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["example"]
	if got := jsonText(example); got != `{"f":1000.0,"n":9007199254740993}` {
		t.Fatal(got)
	}
}

func TestOpenAPIRedactsSensitiveHeadersPreservesHarmlessAndInput(t *testing.T) {
	sensitive := []struct {
		label string
		key   string
		val   string
	}{
		{"authorization_title", "Authorization", "Bearer syn-hdr-auth-01"},
		{"authorization_lower", "authorization", "Bearer syn-hdr-auth-02"},
		{"x_api_key_mixed", "X-Api-Key", "syn-hdr-apikey-01"},
		{"x_api_key_lower", "x-api-key", "syn-hdr-apikey-02"},
		{"x_api_key_upper", "X-API-KEY", "syn-hdr-apikey-03"},
		{"api_key_padded", "  Api-Key  ", "syn-hdr-apikey-04"},
		{"proxy_authorization", "Proxy-Authorization", "Basic syn-hdr-proxy-01"},
		{"cookie_title", "Cookie", "sid=syn-hdr-cookie-01"},
		{"cookie_lower", "cookie", "sid=syn-hdr-cookie-02"},
		{"cookie2", "Cookie2", "sid=syn-hdr-cookie2-01"},
		{"set_cookie", "Set-Cookie", "sid=syn-hdr-setcookie-01"},
		{"www_authenticate", "WWW-Authenticate", "Bearer realm=syn-hdr-wwwauth-01"},
		{"x_auth_token", "X-Auth-Token", "syn-hdr-authtoken-01"},
		{"x_access_token", "X-Access-Token", "syn-hdr-accesstoken-01"},
		{"x_client_secret", "X-Client-Secret", "syn-hdr-secret-01"},
		{"x_user_password", "X-User-Password", "syn-hdr-passw-01"},
		{"x_credential", "X-Credential", "syn-hdr-cred-01"},
	}
	harmless := []struct {
		key string
		val string
	}{
		{"X-Trace", "trace-ok"},
		{"X-Request-Id", "req-id-ok"},
		{"X-Correlation-Id", "corr-ok"},
		{"User-Agent", "otto-test"},
		{"If-None-Match", "etag-1"},
	}
	headers := make([]any, 0, len(sensitive)+len(harmless)+2)
	headers = append(headers,
		map[string]any{"key": "Content-Type", "value": "application/json", "enabled": true},
		map[string]any{"key": "Accept", "value": "application/json", "enabled": true},
	)
	for _, s := range sensitive {
		headers = append(headers, map[string]any{"key": s.key, "value": s.val, "enabled": true})
	}
	for _, h := range harmless {
		headers = append(headers, map[string]any{"key": h.key, "value": h.val, "enabled": true})
	}
	origLen := len(headers)
	reqs := []Request{{
		Name:     "Orders",
		Method:   "GET",
		URL:      "https://fixture.test/v1/orders",
		Headers:  headers,
		BodyMode: "none",
	}}
	doc := CollectionToOpenAPI(Collection{Name: "Orders API"}, reqs)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, s := range sensitive {
		if strings.Contains(text, s.val) {
			t.Fatalf("native OpenAPI export leaked sensitive header category=%s", s.label)
		}
	}
	op := doc["paths"].(map[string]any)["/v1/orders"].(map[string]any)["get"].(map[string]any)
	params, ok := op["parameters"].([]any)
	if !ok || len(params) != len(harmless) {
		t.Fatalf("expected %d harmless header params, got %d (%v)", len(harmless), len(params), op["parameters"])
	}
	for i, h := range harmless {
		pm := params[i].(map[string]any)
		if pm["name"] != h.key || pm["example"] != h.val || pm["in"] != "header" {
			t.Fatalf("harmless header[%d] mismatch: got=%v want=%s:%s", i, pm, h.key, h.val)
		}
	}
	if gotHeaders, ok := reqs[0].Headers.([]any); !ok || len(gotHeaders) != origLen {
		t.Fatalf("CollectionToOpenAPI mutated caller Headers slice: len=%d want=%d", len(gotHeaders), origLen)
	}
}
