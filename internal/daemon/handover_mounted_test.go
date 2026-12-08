package daemon

import "testing"

func TestIntegratedHandoverSourceProtectedRoutes(t *testing.T) {
	t.Parallel()
	f, _, _ := workbenchActualFixture(t)
	for _, tail := range []string{"handover", "handover/brief", "handover/retry", "handover/acknowledge"} {
		status(t, call(t, f.app.handler, "POST", "/api/v1/sessions/missing/"+tail, `{}`, "", nil), 401)
	}
}
