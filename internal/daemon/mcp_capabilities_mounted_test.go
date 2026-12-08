package daemon

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func TestIntegratedMCPCapabilitiesActualWorkspaceAndRetiredAdmission(t *testing.T) {
	f, token, wid := productMountedFixture(t)
	ws, e := workspaces.New(f.store).Get(context.Background(), wid)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(ws.RootPath, "capability.txt"), []byte("ActualSourceMatch\n"), 0600); e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + wid + "/mcp/"
	for _, tail := range []string{"code-search?q=ActualSourceMatch", "proof-pack"} {
		status(t, call(t, f.app.handler, "GET", base+tail, "", "", nil), 401)
	}
	r := call(t, f.app.handler, "GET", base+"code-search?q=ActualSourceMatch", "", token, nil)
	status(t, r, 200)
	var body struct {
		Matches []struct {
			File, Text string
			Line       int
		}
		Root string
	}
	if e = json.Unmarshal(r.Body.Bytes(), &body); e != nil {
		t.Fatal(e)
	}
	if len(body.Matches) != 1 || body.Matches[0].File != "capability.txt" || body.Matches[0].Line != 1 || body.Root != ws.RootPath {
		t.Fatal(r.Body)
	}
	status(t, call(t, f.app.handler, "POST", base+"context-packet", `{"query":"ActualSourceMatch"}`, token, nil), 200)
	r = call(t, f.app.handler, "GET", base+"proof-pack", "", token, nil)
	status(t, r, 200)
	if r.Body.String() != `{"assembled_by":"otto.get_proof_pack"}` {
		t.Fatal(r.Body)
	}
	r = call(t, f.app.handler, "HEAD", base+"code-search?q=ActualSourceMatch", "", token, nil)
	status(t, r, 200)
	if r.Body.Len() != 0 {
		t.Fatal(r.Body)
	}
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", base+"proof-pack", "", token, nil), 503)
}
