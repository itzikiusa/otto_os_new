package runwithotto

import (
	"net/http/httptest"
	"testing"
)

func TestSourceHTTPBindingsPreserveEightPatternsAndMethodBeforeAuth(t *testing.T) {
	_, h, _, _, _, _ := runHTTPFixture(t)
	b := HTTPBindings()
	if len(b) != 8 {
		t.Fatal(b)
	}
	for _, route := range b {
		q := httptest.NewRequest(route.Method, route.Pattern, nil)
		if !h.Handles(q) || !h.AllowsMethod(q) {
			t.Fatal(route)
		}
		q.Method = "OPTIONS"
		if h.AllowsMethod(q) {
			t.Fatal("OPTIONS gained handler", route)
		}
		if route.Method == "GET" {
			q.Method = "HEAD"
			if !h.AllowsMethod(q) {
				t.Fatal(route)
			}
		}
	}
	b[0].Pattern = "forged"
	if HTTPBindings()[0].Pattern == "forged" {
		t.Fatal("mutable source catalog")
	}
	if h.AllowsMethod(httptest.NewRequest("GET", "/api/v1/not-run", nil)) {
		t.Fatal("unmatched path allowed")
	}
}
