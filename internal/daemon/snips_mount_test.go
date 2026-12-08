package daemon

import (
	"otto/internal/state"
	"testing"
)

// Root owns application.go mounting after the concrete helper gate. Preserve
// this real app-level regression independently of direct helper tests.
func TestIntegratedSnipsActualMount(t *testing.T) {
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		base := options.ProviderHost.LookupEnv
		options.ProviderHost.LookupEnv = func(key string) (string, bool) {
			if key == "OTTO_E2E" {
				return "1", true
			}
			if base != nil {
				return base(key)
			}
			return "", false
		}
	})
	_, token := seedAccount(t, f, "private-mounted-snips", true)
	status(t, call(t, f.app.handler, "GET", "/api/v1/snips", "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", "/api/v1/snips", "", token, nil), 200)
}
