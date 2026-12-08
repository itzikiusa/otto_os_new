package daemon

import (
	"otto/internal/secrets"
	"otto/internal/state"
	"testing"
)

func TestIntegratedAPIClientOAuthSourceRoutesMounted(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	status(t, call(t, f.app.handler, "GET", "/api/v1/api-client/oauth2/callback?state=missing", "", "", nil), 200)
	status(t, call(t, f.app.handler, "HEAD", "/api/v1/api-client/oauth2/callback?state=missing", "", "", nil), 200)
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/v1/workspaces/private/api-client/oauth2/token"},
		{"POST", "/api/v1/workspaces/private/api-client/oauth2/authorize"},
		{"GET", "/api/v1/workspaces/private/api-client/oauth2/flows/missing"},
	} {
		status(t, call(t, f.app.handler, c.method, c.path, "", "", nil), 401)
	}
}
