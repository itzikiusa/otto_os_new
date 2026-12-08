package daemon

import "testing"

func TestIntegratedE2ESeedsMissingMountRED(t *testing.T) {
	f, _, ws := workbenchActualFixture(t)
	for _, tail := range []string{"review", "findings"} {
		status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/__e2e/"+tail, `{}`, "", nil), 401)
	}
}
