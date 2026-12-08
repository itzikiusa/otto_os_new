package daemon

import (
	"context"
	"testing"
)

func TestResidualOrchestratorActualNoStartMount(t *testing.T) {
	ctx := context.Background()
	db, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	o := privateFixtureBootOptions(t)
	o.apiOrigin = "http://127.0.0.1:47992"
	app, e := newApplication(ctx, db, o)
	if e != nil {
		t.Fatal(e)
	}
	defer app.Close()
	for _, tail := range []string{"orchestrate", "orchestrate/execute"} {
		path := "/api/v1/workspaces/01ARZ3NDEKTSV4RRFFQ69G5FAV/" + tail
		for _, method := range []string{"POST", "HEAD", "PUT"} {
			w := call(t, app.handler, method, path, "{", "", nil)
			if w.Code != 401 {
				t.Fatalf("actual unmounted %s %s: %d %s", method, tail, w.Code, w.Body.String())
			}
		}
	}
}
