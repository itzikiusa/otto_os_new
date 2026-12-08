package awshttp

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"otto/internal/auth"
	"otto/internal/core"
)

func TestReviewInvalidUTF8PathRecognizedThenAdmittedBeforeExtraction(t *testing.T) {
	f := setup(t)
	resolve, guard := 0, 0
	f.resolve = func(*http.Request) (auth.Context, error) {
		resolve++
		return auth.Context{RealUser: f.root, EffectiveUser: f.root}, nil
	}
	f.guard = func(*http.Request, auth.Context, string) error { guard++; return nil }
	before := f.svc.CLIStats().SpawnedTotal
	for _, c := range []struct{ method, path, key string }{
		{"GET", "/api/v1/aws/accounts/%FF", "id"}, {"HEAD", "/api/v1/aws/accounts/%FF", "id"},
		{"GET", "/api/v1/aws/accounts/fixture/ec2/instances/%FF", "instance_id"},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		if !f.h.Handles(r) {
			t.Fatal("captured malformed parameter lost route topology", c.path)
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		message := "Invalid URL: Invalid UTF-8 in `" + c.key + "`"
		if w.Code != 400 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatal(w.Code, w.Body.String(), w.Header())
		}
		if c.method == "HEAD" {
			if w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(message)) {
				t.Fatal(w.Body.String(), w.Header())
			}
		} else if w.Body.String() != message {
			t.Fatal(w.Body.String())
		}
	}
	if resolve != 3 || guard != 3 || f.svc.CLIStats().SpawnedTotal != before {
		t.Fatal("auth/admission/native ordering", resolve, guard, f.svc.CLIStats())
	}
	f.resolve = func(*http.Request) (auth.Context, error) { return auth.Context{}, core.Error{Kind: core.Unauthorized} }
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/aws/accounts/%FF", nil))
	if w.Code != 401 || guard != 3 {
		t.Fatal("authentication must precede extractor", w.Code, guard)
	}
	f.resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{RealUser: f.root, EffectiveUser: f.root}, nil
	}
	f.guard = func(*http.Request, auth.Context, string) error {
		return core.Error{Kind: core.Forbidden, Detail: "private admission refusal"}
	}
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/aws/accounts/%FF", nil))
	if w.Code != 403 || f.svc.CLIStats().SpawnedTotal != before {
		t.Fatal("admission must precede extractor", w.Code)
	}
}
