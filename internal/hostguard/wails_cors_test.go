package hostguard

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWailsNativeOriginRequiresExplicitOwnedBootOption(t *testing.T) {
	source := fixtureGuard()
	opts := fixtureOptions()
	opts.AllowWailsNativeOrigin = true
	native := New(opts)
	for _, origin := range []string{"wails://wails", "wails://wails/", "wails://wails:17700", "wails://evil", "wails://wails.example", "WAILS://wails", "wails://WAILS", "null", "otto://app", "https://wails"} {
		if source.IsAllowedOriginFor(origin, "127.0.0.1") {
			t.Fatalf("default/source policy expanded for %q", origin)
		}
		if got, want := native.IsAllowedOriginFor(origin, "127.0.0.1"), origin == "wails://wails"; got != want {
			t.Fatalf("native origin %q allowed=%v want %v", origin, got, want)
		}
	}
	for _, origin := range []string{"tauri://localhost", "http://tauri.localhost", "https://127.0.0.1:7700", "http://localhost:5173"} {
		if !source.IsAllowedOriginFor(origin, "") || !native.IsAllowedOriginFor(origin, "") {
			t.Fatalf("source allowance changed: %s", origin)
		}
	}
}

func TestWailsCORSPreflightAndRegularResponseUseExactOrigin(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		opts := fixtureOptions()
		opts.AllowWailsNativeOrigin = enabled
		g := New(opts)
		for _, method := range []string{http.MethodOptions, http.MethodGet} {
			called := false
			handler := g.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(http.StatusNoContent) }))
			request := httptest.NewRequest(method, "http://127.0.0.1:19453/api/v1/meta", nil)
			request.Header.Set("Origin", "wails://wails")
			request.Header.Set("Access-Control-Request-Method", "GET")
			request.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			want := ""
			if enabled {
				want = "wails://wails"
			}
			if response.Header().Get("Access-Control-Allow-Origin") != want {
				t.Fatal(enabled, method, response.Header())
			}
			if called != (method == http.MethodGet) {
				t.Fatal("source preflight routing behavior changed")
			}
			if response.Header().Get("Access-Control-Allow-Credentials") != "" {
				t.Fatal("native opt-in invented credential sharing")
			}
			if method == http.MethodOptions && (response.Header().Get("Access-Control-Allow-Headers") != corsHeaders || response.Header().Get("Access-Control-Allow-Methods") != corsMethods) {
				t.Fatal("source preflight grants changed")
			}
		}
	}
}
