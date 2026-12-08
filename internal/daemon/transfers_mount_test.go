package daemon

import "testing"

func TestApplicationMountsTransferRoutesBeforeDatabaseDispatch(t *testing.T) {
	f := composedDatabaseFixture(t)
	base := "/api/v1/connections/" + f.connection + "/db/transfers/"
	status(t, call(t, f.boot.app.handler, "GET", base+"capabilities", "", "", nil), 401)
	// An authenticated Redis connection is rejected as an unsupported transfer
	// engine by the real adapter, rather than falling through as an unknown route.
	w := call(t, f.boot.app.handler, "GET", base+"capabilities", "", f.token, nil)
	if w.Code == 404 || w.Code == 500 || w.Code == 200 {
		t.Fatalf("expected concrete unsupported-engine denial, got %d: %s", w.Code, w.Body.String())
	}
}
