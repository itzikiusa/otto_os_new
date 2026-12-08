package daemon

import (
	"otto/internal/secrets"
	"otto/internal/state"
	"testing"
)

// Kept offgraph until root installs the actual helper in application composition.
func TestIntegratedShareManagementMount(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	_, token := seedAccount(t, f, "private-share-mount", true)
	for _, path := range []string{"/api/v1/security-posture", "/api/v1/audit-log", "/api/v1/auth/shares", "/api/v1/email-sender"} {
		t.Run(path, func(t *testing.T) { status(t, call(t, f.app.handler, "GET", path, "", token, nil), 200) })
	}
	// Custom selected credentials expose no retained source control, preserving404.
	status(t, call(t, f.app.handler, "GET", "/api/v1/admin/secrets/status", "", token, nil), 404)
}
