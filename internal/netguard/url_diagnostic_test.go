package netguard

import (
	"errors"
	whatwgerrors "github.com/nlnwa/whatwg-url/errors"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"net/http"
	"strings"
	"testing"
)

func TestParseURLFailureOmitsInputAndRetainsTypedReason(t *testing.T) {
	for _, raw := range []string{"http://fixture-user:fixture-password@bad%xx/", "http://fixture-user:fixture-password@[::invalid]/", "http://fixture-user:fixture-password@public.example:99999/"} {
		_, err := ParseURL(raw)
		if err == nil {
			t.Fatal("malformed URL accepted")
		}
		if strings.Contains(err.Error(), "fixture-user") || strings.Contains(err.Error(), "fixture-password") || strings.Contains(err.Error(), raw) {
			t.Fatal("URL diagnostic disclosed request input")
		}
		var parsed *whatwgerrors.ValidationError
		if !errors.As(err, &parsed) || parsed.Type() == "" || !parsed.Failure() {
			t.Fatal("typed WHATWG parser reason lost")
		}
		if parsed.Url() != "" {
			t.Fatal("typed diagnostic retained input URL")
		}
		_, originalErr := whatwg.Parse(raw)
		var original *whatwgerrors.ValidationError
		if !errors.As(originalErr, &original) || parsed.Type() != original.Type() || parsed.Description() != original.Description() || parsed.Failure() != original.Failure() {
			t.Fatal("typed parser kind/description changed")
		}
		for cause := error(parsed); cause != nil; cause = errors.Unwrap(cause) {
			if strings.Contains(cause.Error(), "fixture-password") {
				t.Fatal("wrapped parser cause retained credentials")
			}
		}
	}
}

func TestSourceRedirectParserFailureOmitsLocationCredentials(t *testing.T) {
	previous, _ := http.NewRequest(http.MethodGet, "https://public.example/", nil)
	next, _ := http.NewRequest(http.MethodGet, "https://public.example/next", nil)
	next.Response = &http.Response{Request: previous, Header: make(http.Header)}
	next.Response.Header.Set("Location", "http://fixture-user:fixture-password@bad%xx/")
	err := SourceRedirectPolicy(next, []*http.Request{previous})
	if err == nil {
		t.Fatal("invalid redirect accepted")
	}
	if strings.Contains(err.Error(), "fixture-user") || strings.Contains(err.Error(), "fixture-password") {
		t.Fatal("redirect parser diagnostic disclosed location credentials")
	}
}
