package daemon

import (
	"strings"
	"testing"
)

func TestApplicationMountsConcreteDatabaseRuntime(t *testing.T) {
	f := composedDatabaseFixture(t)
	base := "/api/v1/connections/" + f.connection + "/db/"
	status(t, call(t, f.boot.app.handler, "GET", base+"capabilities", "", "", nil), 401)
	w := call(t, f.boot.app.handler, "GET", base+"capabilities", "", f.viewerToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"engine":"redis"`) {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.boot.app.handler, "POST", base+"query", `{"statement":"GET key","node":"kdb:003"}`, f.token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "private-db3-value") || f.reads.Load() != 1 {
		t.Fatalf("application did not execute the actual private Redis query: %s; reads=%d", w.Body.String(), f.reads.Load())
	}
	w = call(t, f.boot.app.handler, "GET", base+"history", "", f.token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "GET key") {
		t.Fatal("application query history was not persisted", w.Body.String())
	}
}

func TestApplicationMountsDatabaseAssistantAndPublicKeyTool(t *testing.T) {
	f := composedDatabaseFixture(t)
	base := "/api/v1/connections/" + f.connection + "/db/"
	status(t, call(t, f.boot.app.handler, "POST", base+"assist", `{"question":"private question"}`, "", nil), 401)
	status(t, call(t, f.boot.app.handler, "POST", base+"assist", `{"question":1}`, f.token, nil), 422)
	status(t, call(t, f.boot.app.handler, "POST", "/api/v1/db-assist/missing/query", `{"sql":1}`, "", nil), 422)
	status(t, call(t, f.boot.app.handler, "POST", "/api/v1/db-assist/missing/query", `{"sql":"GET key"}`, "", nil), 404)
}

func TestApplicationMountsConcreteDatabaseDrafter(t *testing.T) {
	f := composedDatabaseFixture(t)
	if f.boot.app.database.handlerOptions.Drafter == nil {
		t.Fatal("actual orchestrator drafter is not mounted")
	}
}
