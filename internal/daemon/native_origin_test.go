package daemon

import (
	"net/http"
	"testing"

	"otto/internal/state"
)

func TestIntegratedNativeOriginRequiresExplicitDesktopOptIn(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary HTTP default", true: "explicit desktop"}[enabled], func(t *testing.T) {
			f := integrated(t, func(_ *state.Store, options *BootOptions) {
				options.HostOptions.AllowWailsNativeOrigin = enabled
			})
			for _, origin := range []string{"wails://wails", "wails://other", "wails://wails/", "null"} {
				for _, method := range []string{"GET", "OPTIONS"} {
					response := call(t, f.app.handler, method, "/api/v1/health", "", "", func(r *http.Request) {
						r.Header.Set("Origin", origin)
					})
					wantOrigin := ""
					if enabled && origin == "wails://wails" {
						wantOrigin = origin
					}
					// Source CORS withholds the browser grant rather than rejecting
					// the underlying request; preflights also return 200.
					status(t, response, 200)
					if got := response.Header().Get("Access-Control-Allow-Origin"); got != wantOrigin {
						t.Fatalf("enabled=%t %s origin=%q: CORS=%q want %q", enabled, method, origin, got, wantOrigin)
					}
				}
			}
		})
	}
}
