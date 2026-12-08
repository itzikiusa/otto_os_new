package hostguard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFixedLengthTransferCORSExposesProofWithoutChangingLegacy(t *testing.T) {
	guard := fixtureGuard()
	handler := guard.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	for _, target := range []string{"/api/v1/connections/private/db/transfers/export?download_completion=fixed-length", "/api/v1/connections/private/db/transfers/export", "/api/v1/health?download_completion=fixed-length"} {
		request := httptest.NewRequest("POST", target, nil)
		request.Header.Set("Origin", "http://localhost:5173")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		exposed := response.Header().Get("Access-Control-Expose-Headers")
		if target == "/api/v1/connections/private/db/transfers/export?download_completion=fixed-length" {
			for _, name := range []string{"etag", "traceparent", "x-otto-route", "content-disposition", "x-otto-artifact-completion"} {
				if !strings.Contains(exposed, name) {
					t.Errorf("missing %s in %s", name, exposed)
				}
			}
		} else if exposed != corsExposed {
			t.Fatalf("legacy exposure changed %s", exposed)
		}
		if response.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
			t.Fatal("origin authority changed")
		}
	}
}
