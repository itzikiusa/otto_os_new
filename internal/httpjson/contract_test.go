package httpjson_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/httpjson"
)

// Expected text/status follows axum0.8.9 Json/from_bytes + rejection macros,
// serde_json1.0.151 and serde_path_to_error0.1.20. No Rust process was executed
// to manufacture a baseline; coordinator may add a pinned differential oracle.
var onboarding = httpjson.Schema{Name: "OnboardRootReq", Fields: []httpjson.Field{
	{Name: "password", Kind: httpjson.String, Required: true},
	{Name: "display_name", Kind: httpjson.String, Nullable: true},
}}

func extract(t *testing.T, body, content string, schema httpjson.Schema) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	if content != "" {
		r.Header.Set("Content-Type", content)
	}
	w := httptest.NewRecorder()
	_, ok := httpjson.Decode(w, r, schema)
	return w, ok
}
func TestAxumExactRejectionsAndKnownUnicode(t *testing.T) {
	for _, tc := range []struct {
		name, body, content string
		status              int
		want                string
	}{
		{"media", `{}`, "text/plain", 415, "Expected request with `Content-Type: application/json`"},
		{"missing", `{}`, "application/json", 422, "Failed to deserialize the JSON body into the target type: missing field `password` at line 1 column 2"},
		{"case", `{"Password":"long password"}`, "application/json", 422, "Failed to deserialize the JSON body into the target type: missing field `password` at line 1 column 28"},
		{"null", `{"password":null}`, "application/json", 422, "Failed to deserialize the JSON body into the target type: password: invalid type: null, expected a string at line 1 column 16"},
		{"bool", `{"password":true}`, "application/json", 422, "Failed to deserialize the JSON body into the target type: password: invalid type: boolean `true`, expected a string at line 1 column 16"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, ok := extract(t, tc.body, tc.content, onboarding)
			if ok || w.Code != tc.status || w.Body.String() != tc.want {
				t.Fatalf("ok=%v HTTP%d body=%q wantHTTP%d %q", ok, w.Code, w.Body.String(), tc.status, tc.want)
			}
			if w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
				t.Fatal(w.Header())
			}
		})
	}
	for _, body := range []string{`{"password":"\ud800"}`, `{"password":"\udc00"}`, "{\"password\":\"\xff\"}"} {
		w, ok := extract(t, body, "application/json", onboarding)
		if ok || w.Code != 400 {
			t.Fatalf("invalid Unicode accepted: %q HTTP%d %s", body, w.Code, w.Body.String())
		}
	}
}
func TestIgnoredUnknownFieldsStayTolerant(t *testing.T) {
	for _, body := range []string{
		`{"password":"long password","extra":"\ud800","extra":null}`,
		"{\"password\":\"long password\",\"extra\":\"\xff\"}",
		`{"password":"long password","Display_Name":false}`,
	} {
		w, ok := extract(t, body, "application/json", onboarding)
		if !ok {
			t.Fatalf("source ignored value was tightened: %q HTTP%d %s", body, w.Code, w.Body.String())
		}
	}
}
func TestFieldErrorsPrecedeLaterMalformedValues(t *testing.T) {
	body := `{"password":true,"later":`
	w, ok := extract(t, body, "application/json", onboarding)
	if ok || w.Code != 422 || !strings.Contains(w.Body.String(), "password: invalid type: boolean `true`") {
		t.Fatalf("late syntax masked first typed error: HTTP%d %q", w.Code, w.Body.String())
	}
	body = `{"password":"long password","password":`
	w, ok = extract(t, body, "application/json", onboarding)
	if ok || w.Code != 422 || !strings.Contains(w.Body.String(), "duplicate field `password`") {
		t.Fatalf("late value masked duplicate known key: HTTP%d %q", w.Code, w.Body.String())
	}
}
func TestKnownValueCannotIgnoreUnicodeAndOptionalNullability(t *testing.T) {
	schema := httpjson.Schema{Name: "Connection", Fields: []httpjson.Field{{Name: "params", Kind: httpjson.Value, Required: true}, {Name: "confirm", Kind: httpjson.Bool}}}
	for _, body := range []string{`{"params":{"nested":"\ud800"}}`, `{"params":null,"confirm":null}`} {
		w, ok := extract(t, body, "application/json", schema)
		if ok {
			t.Fatalf("known Value/bool accepted: %q %s", body, w.Body.String())
		}
	}
	w, ok := extract(t, `{"params":null}`, "application/vnd.otto+json", schema)
	if !ok {
		t.Fatalf("required Value null refused HTTP%d %s", w.Code, w.Body.String())
	}
}
func TestBodyLimitExactTextNoNewline(t *testing.T) {
	body := `{"password":"` + strings.Repeat("x", 2*1024*1024) + `"}`
	w, ok := extract(t, body, "application/json", onboarding)
	if ok || w.Code != http.StatusRequestEntityTooLarge || w.Body.String() != "Failed to buffer the request body: length limit exceeded" {
		t.Fatalf("HTTP%d %q", w.Code, w.Body.String())
	}
}

func TestIgnoredDeepValueIsNotTightenedToTypedValueRecursionLimit(t *testing.T) {
	nested := strings.Repeat("[", 256) + "0" + strings.Repeat("]", 256)
	w, ok := extract(t, `{"password":"long password","ignored":`+nested+`}`, "application/json", onboarding)
	if !ok {
		t.Fatalf("IgnoredAny inherited typed recursion cap: HTTP%d %s", w.Code, w.Body.String())
	}
	schema := httpjson.Schema{Name: "Typed", Fields: []httpjson.Field{{Name: "value", Kind: httpjson.Value, Required: true}}}
	w, ok = extract(t, `{"value":`+nested+`}`, "application/json", schema)
	if ok || w.Code != 400 || !strings.Contains(w.Body.String(), "recursion limit exceeded") {
		t.Fatalf("typed Value lost recursion bound: HTTP%d %s", w.Code, w.Body.String())
	}
}
func TestPositionalStructRequiresOptionSlotsWithoutSerdeDefault(t *testing.T) {
	w, ok := extract(t, `["long password"]`, "application/json", onboarding)
	if ok || w.Code != 422 || !strings.Contains(w.Body.String(), "invalid length 1, expected struct OnboardRootReq with 2 elements") {
		t.Fatalf("missing positional Option accepted: HTTP%d %s", w.Code, w.Body.String())
	}
	w, ok = extract(t, `["long password",null]`, "application/json", onboarding)
	if !ok {
		t.Fatalf("explicit positional Option null refused: HTTP%d %s", w.Code, w.Body.String())
	}
}
