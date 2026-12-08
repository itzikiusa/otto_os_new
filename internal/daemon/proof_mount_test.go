package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/proof"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func TestIntegratedProofActualMountedRoutesAndPersistence(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	for _, path := range []string{"/api/v1/workspaces/absent/proof-packs", "/api/v1/workspaces/absent/proof-summary", "/api/v1/proof-packs/absent", "/api/v1/reviews/absent/proof-pack", "/api/v1/repos/absent/proof-config"} {
		t.Run(path, func(t *testing.T) { status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401) })
	}
	owner, token := seedAccount(t, f, "proof-mounted-root", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Private proof", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/proof-packs"
	w := call(t, f.app.handler, "POST", base, `{"work_item_kind":"manual","work_item_id":"owned","title":"Actual mounted proof"}`, token, nil)
	status(t, w, 200)
	var pack proof.Pack
	if err := json.Unmarshal(w.Body.Bytes(), &pack); err != nil || pack.ID == "" {
		t.Fatal(pack, err)
	}
	w = call(t, f.app.handler, "GET", base, "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), pack.ID) {
		t.Fatal("actual persisted pack absent", w.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/proof-packs/"+pack.ID, "", token, nil), 200)
	w = call(t, f.app.handler, "HEAD", base, "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD emitted body", w.Body.String())
	}
}
