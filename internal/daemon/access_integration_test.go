package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/workspaces"
)

func TestIntegratedResourceCapabilitiesUseActualPolicy(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	root, token := seedAccount(t, f, "resource-capabilities-root", true)
	workspace, err := workspaces.New(f.store).Create(context.Background(), "Private access workspace", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := connectionsrepo.New(f.store).Create(context.Background(), connectionsrepo.NewConnection{
		WorkspaceID: &workspace.ID, Name: "private capability fixture", Kind: connectionsrepo.Clickhouse,
		Params: json.RawMessage(`{"host":"127.0.0.1","port":1}`), CreatedBy: root.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/access/connection/" + connection.ID + "/capabilities?child=private_database"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), http.StatusUnauthorized)
	w := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, w, http.StatusOK)
	var result struct {
		Mode       string `json:"mode"`
		Operations map[string]struct {
			Allowed bool     `json:"allowed"`
			Reason  string   `json:"reason"`
			Rules   []string `json:"matched_rule_ids"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Mode != "enforced" || !result.Operations["db_query"].Allowed || result.Operations["db_query"].Reason != "root" || len(result.Operations["db_query"].Rules) != 0 {
		t.Fatal("expected actual enforced policy evaluation and self redaction", w.Body.String())
	}
	status(t, call(t, f.app.handler, "HEAD", path, "", token, nil), 200)
	w = call(t, f.app.handler, "POST", strings.Split(path, "?")[0]+"/batch", `{"children":["private_database"]}`, token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"db_query"`) {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/access/connection/missing/capabilities", "", token, nil), 404)
}
