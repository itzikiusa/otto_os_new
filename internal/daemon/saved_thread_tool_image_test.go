//go:build darwin || linux

package daemon

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

func TestMountedSavedThreadToolImageUsesOwnedRasterOnly(t *testing.T) {
	ctx := t.Context()
	profile, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(profile, "otto.db")
	const stamp = "2025-12-01T00:00:00Z"
	const itemID = "tool/view-image"
	files := filepath.Join(profile, "runtime-attachments", "saved")
	external := filepath.Join(t.TempDir(), "outside.png")
	foreign := filepath.Join(profile, "runtime-attachments", "sibling", "retained")
	attachments := []map[string]string{
		{"id": "retained", "kind": "file", "mime": "image/png"},
		{"id": "missing", "kind": "file", "mime": "image/png"},
		{"id": "alias", "kind": "file", "mime": "image/png"},
		{"id": "wrong", "kind": "file", "mime": "image/png"},
		{"id": "large", "kind": "file", "mime": "image/png"},
		{"id": "hardlink", "kind": "file", "mime": "image/png"},
	}
	paths := []string{
		filepath.Join(files, "retained"), filepath.Join(files, "missing"), filepath.Join(files, "alias"),
		filepath.Join(files, "wrong"), filepath.Join(files, "large"), filepath.Join(files, "hardlink"),
		filepath.Join(files, "unreferenced"), foreign, external, "https://fixture.invalid/remote.png",
	}
	marshal := func(v any) []byte {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	msg := marshal(map[string]any{
		"id": "prompt", "type": "user_message", "ordinal": 1, "attachments": attachments,
	})
	tool := marshal(map[string]any{
		"id": itemID, "type": "dynamic_tool", "tool_name": "view_image", "ordinal": 2,
		"status": "completed", "image_files": paths,
	})
	wrongTool := marshal(map[string]any{
		"id": "wrong-tool", "type": "dynamic_tool", "tool_name": "external_image", "ordinal": 3,
		"status": "completed", "image_files": paths[:1],
	})
	ledger := seedMCPReleaseProfile(t, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			('owner','owner','disabled','Owner',0,'`+stamp+`'),('member','member','disabled','Member',0,'`+stamp+`'),
			('outsider','outsider','disabled','Outsider',0,'`+stamp+`');
			INSERT INTO workspaces(id,name,root_path,created_at) VALUES('shared','Shared','/fixture/shared','`+stamp+`');
			INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('shared','owner','editor'),('shared','member','viewer');
			INSERT INTO user_feature_grants(user_id,feature,capability)
			VALUES('owner','agents','edit'),('member','agents','view'),('outsider','agents','edit');
			INSERT INTO agent_runtime_sessions(id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,last_seq) VALUES
			('saved','shared','codex','Saved','/fixture/shared',1,'owner','`+stamp+`','`+stamp+`',3),
			('sibling','shared','codex','Sibling','/fixture/shared',1,'owner','`+stamp+`','`+stamp+`',3),
			('active','shared','codex','Active','/fixture/shared',0,'owner','`+stamp+`','`+stamp+`',3);
			INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
			VALUES('active','go_continuation','control',0,'{"generation":"fixture-active","phase":"ready"}');`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			('saved','turn_item','prompt',1,?),('saved','turn_item',?,2,?),('saved','turn_item','wrong-tool',3,?),
			('sibling','turn_item','prompt',1,?),('sibling','turn_item',?,2,?),
			('active','turn_item','prompt',1,?),('active','turn_item',?,2,?)`,
			msg, itemID, tool, wrongTool, msg, itemID, tool, msg, itemID, tool)
		return err
	})
	store, err := state.OpenExistingProfile(ctx, db, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, dir := range []string{files, filepath.Dir(foreign)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a5V8AAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		paths[0]: png, paths[3]: []byte("<svg>"), paths[4]: png, paths[6]: png, external: png, foreign: png,
	} {
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(paths[4], savedToolImageLimit+1); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, paths[2]); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(external, paths[5]); err != nil {
		t.Fatal(err)
	}

	tokens := auth.New(store)
	router := newRouter()
	mountSavedClosedThreads(router, store, tokens, access.NewGrantsRepo(store))
	bearer := func(id string) string {
		t.Helper()
		token, err := tokens.Issue(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	owner := bearer("owner")
	const suffix = "/items/tool%2Fview-image/images/"
	const route = "/api/v1/runtime-sessions/saved" + suffix
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		response := call(t, router, method, route+"0", "", owner, nil)
		status(t, response, http.StatusOK)
		var want []byte
		if method == http.MethodGet {
			want = png
		}
		if !bytes.Equal(response.Body.Bytes(), want) || response.Header().Get("Content-Length") != strconv.Itoa(len(png)) ||
			response.Header().Get("Content-Type") != "image/png" || response.Header().Get("Content-Security-Policy") != "sandbox" ||
			response.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s changed the retained raster response: %v", method, response.Header())
		}
	}
	for index := 1; index <= len(paths); index++ {
		result := call(t, router, http.MethodGet, route+strconv.Itoa(index), "", owner, nil)
		status(t, result, http.StatusNotFound)
		if bytes.Contains(result.Body.Bytes(), png) || bytes.Contains(result.Body.Bytes(), []byte(profile)) {
			t.Fatal("refused image exposed fixture bytes or a path")
		}
	}
	status(t, call(t, router, http.MethodGet, route+"0", "", bearer("member"), nil), http.StatusForbidden)
	status(t, call(t, router, http.MethodGet, route+"0", "", bearer("outsider"), nil), http.StatusForbidden)
	status(t, call(t, router, http.MethodGet, "/api/v1/runtime-sessions/active"+suffix+"0", "", owner, nil), http.StatusNotFound)
	status(t, call(t, router, http.MethodGet, "/api/v1/runtime-sessions/sibling"+suffix+"0", "", owner, nil), http.StatusNotFound)
	status(t, call(t, router, http.MethodGet, "/api/v1/runtime-sessions/saved/items/wrong-tool/images/0", "", owner, nil), http.StatusNotFound)
	status(t, call(t, router, http.MethodGet, route+"0", "", "", nil), http.StatusUnauthorized)
	if mcpReleaseLedgerWitness(t, store.Reader) != ledger {
		t.Fatal("tool-image preview changed the retained release ledger")
	}
}
