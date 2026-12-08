package daemon

import (
	"context"
	"otto/internal/access"
	"otto/internal/modelcatalog"
	"strings"
	"testing"
)

func TestIntegratedModelCatalogActualDurableReadRoutes(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "private-mounted-catalog", true)
	for _, rt := range []struct{ method, path string }{{"GET", "/api/v1/providers/models"}, {"POST", "/api/v1/providers/models/refresh"}} {
		status(t, call(t, f.app.handler, rt.method, rt.path, "{", "", nil), 401)
	}
	if e := modelcatalog.NewRepository(f.store).AddManual(context.Background(), "custom-fixture", "private-model", "Private Label", "private notes"); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "GET", "/api/v1/providers/models", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"claude":{"models":[]`) || !strings.Contains(w.Body.String(), `"id":"private-model","label":"Private Label","source":"manual"`) {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.app.handler, "HEAD", "/api/v1/providers/models", "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
	viewer, viewToken := seedAccount(t, f, "private-mounted-catalog-viewer", false)
	if e := f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/providers/models", "", viewToken, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/providers/models/refresh", "{", viewToken, nil), 403)
}
