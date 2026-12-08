package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/workspaces"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type vaultHTTPFixture struct {
	engine         *Engine
	handler        http.Handler
	root, base, ws string
	tokens         map[string]string
}

func httpFixture(t *testing.T) *vaultHTTPFixture {
	t.Helper()
	eng, root := engineFixture(t)
	pool := eng.store.pool
	ctx := context.Background()
	tokens := auth.New(pool)
	f := &vaultHTTPFixture{engine: eng, root: root, tokens: map[string]string{}}
	users := map[string]identity.User{}
	for _, name := range []string{"root", "editor", "viewer", "outsider"} {
		u, e := identity.New(pool).Create(ctx, name, "private fixture", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		users[name] = u
		token, _, e := tokens.IssueAPIToken(ctx, u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.tokens[name] = token
		if name != "root" {
			cap := access.Edit
			if name == "viewer" {
				cap = access.View
			}
			if e = access.NewGrantsRepo(pool).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Product, Capability: cap}}); e != nil {
				t.Fatal(e)
			}
		}
	}
	ws, e := workspaces.New(pool).Create(ctx, "Vault HTTP", t.TempDir(), users["editor"].ID)
	if e != nil {
		t.Fatal(e)
	}
	f.ws = ws.ID
	if e = workspaces.New(pool).SetMember(ctx, ws.ID, users["viewer"].ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	f.handler, e = NewHTTP(HTTPOptions{Engine: eng, Resolve: func(r *http.Request) (auth.Context, error) {
		return tokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Policy: NewHTTPPolicy(pool, func(*http.Request, auth.Context, string) error { return nil })})
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/vault/vaults"
	response := f.request("root", "POST", base, map[string]any{"name": "Private", "root_path": root, "okf": true})
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var v VaultRec
	if e = json.Unmarshal(response.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	f.base = base + "/" + strconv.FormatInt(v.ID, 10)
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *vaultHTTPFixture) request(user, method, path string, value any) *httptest.ResponseRecorder {
	var body []byte
	if value != nil {
		body, _ = json.Marshal(value)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if value != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	}
	out := httptest.NewRecorder()
	f.handler.ServeHTTP(out, req)
	return out
}
func TestSourceHTTPRealRoleGatesReadPOSTsAndRecoveryRoundtrip(t *testing.T) {
	f := httpFixture(t)
	for _, tc := range []struct {
		user, method, path string
		body               any
		status             int
	}{
		{"", "GET", f.base + "/status", nil, 401}, {"outsider", "GET", f.base + "/status", nil, 403},
		{"viewer", "POST", f.base + "/search", map[string]any{}, 200}, {"viewer", "POST", f.base + "/okf/validate", nil, 200},
		{"viewer", "PUT", f.base + "/file", map[string]any{"path": "a.txt", "content": "denied"}, 403},
		{"editor", "PUT", f.base + "/note", map[string]any{"path": "a.md", "content": "# One", "if_hash": ""}, 200},
		{"viewer", "GET", f.base + "/note?path=a.md", nil, 200},
		{"editor", "PUT", f.base + "/note", map[string]any{"path": "a.md", "content": "# Two"}, 200},
		{"viewer", "GET", f.base + "/history?path=a.md", nil, 200},
		{"editor", "DELETE", f.base + "/note?path=a.md", nil, 204},
	} {
		out := f.request(tc.user, tc.method, tc.path, tc.body)
		if out.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, out.Code, out.Body.String())
		}
	}
	out := f.request("viewer", "GET", f.base+"/trash", nil)
	if out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	var entries []VaultTrashEntry
	if e := json.Unmarshal(out.Body.Bytes(), &entries); e != nil || len(entries) != 1 {
		t.Fatal(entries, e)
	}
	restore := f.base + "/trash/" + entries[0].ID + "/restore"
	if out = f.request("viewer", "POST", restore, map[string]any{}); out.Code != 403 {
		t.Fatal(out.Code, out.Body.String())
	}
	if out = f.request("editor", "POST", restore, map[string]any{}); out.Code != 200 || out.Body.String() != `{"path":"a.md"}` {
		t.Fatal(out.Code, out.Body.String())
	}
	out = f.request("editor", "GET", f.base+"/asset?path=missing.txt", nil)
	if out.Code != 404 || !strings.Contains(out.Body.String(), "not found: asset missing.txt") {
		t.Fatal(out.Code, out.Body.String())
	}
	for _, path := range []string{"status", "dir", "tags", "switcher", "graph", "backlinks?path=a.md", "history", "note?path=a.md"} {
		out = f.request("viewer", "GET", f.base+"/"+path, nil)
		if out.Code != 200 {
			t.Fatal(path, out.Code, out.Body.String())
		}
	}
	if err := os.WriteFile(filepath.Join(f.root, "credentials"), []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if out = f.request("editor", "GET", f.base+"/asset?path=credentials", nil); out.Code != 403 {
		t.Fatal("key asset", out.Code, out.Body.String())
	}
	if out = f.request("editor", "POST", f.base+"/folder", map[string]any{"path": "empty/new"}); out.Code != 204 {
		t.Fatal(out.Code, out.Body.String())
	}
	if out = f.request("editor", "POST", f.base+"/rename", map[string]any{"from": "a.md", "to": "moved.md"}); out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	if out = f.request("viewer", "HEAD", f.base+"/status", nil); out.Code != 200 || out.Body.Len() != 0 || out.Header().Get("Content-Length") == "" {
		t.Fatal(out.Code, out.Body.String(), out.Header())
	}
}
func TestSourceHTTPTextDecodedFourMiBLimitIncludesWorstCaseEscaping(t *testing.T) {
	f := httpFixture(t)
	for _, tc := range []struct {
		name string
		size int
		unit string
	}{{"two.json", 2*1024*1024 + 1, "x"}, {"four.json", 4 * 1024 * 1024, "x"}, {"escaped.json", 4 * 1024 * 1024, "\x00"}} {
		out := f.request("editor", "PUT", f.base+"/file", map[string]any{"path": tc.name, "content": strings.Repeat(tc.unit, tc.size), "if_hash": ""})
		if out.Code != 200 {
			t.Fatal(tc.name, out.Code, out.Body.String())
		}
		st, e := os.Stat(filepath.Join(f.root, tc.name))
		if e != nil || st.Size() != int64(tc.size) {
			t.Fatal(st, e)
		}
	}
	out := f.request("editor", "PUT", f.base+"/file", map[string]any{"path": "too.json", "content": strings.Repeat("x", 4*1024*1024+1)})
	if out.Code != 413 || !strings.Contains(out.Body.String(), `"code":"payload_too_large"`) {
		t.Fatal(out.Code, out.Body.String())
	}
	if _, e := os.Stat(filepath.Join(f.root, "too.json")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
func TestSourceHTTPExtractionBeforeWorkspaceGateAndRootVet(t *testing.T) {
	f := httpFixture(t)
	for _, tc := range []struct {
		method, path, raw string
		status            int
		fragment          string
	}{
		{"GET", f.base + "/graph?tags=1", "", 400, "provided string was not"},
		{"GET", f.base + "/graph?depth=-1", "", 400, "invalid digit"},
		{"GET", f.base + "/backlinks", "", 400, "missing field `path`"},
		{"GET", f.base + "/dir?path=a&path=b", "", 400, "duplicate field"},
		{"PUT", f.base + "/note", `{"path":"x.md","content":"x","autosave":null}`, 422, "invalid type"},
		{"PUT", f.base + "/note", `{"path":"x.md","path":"y.md","content":"x"}`, 422, "duplicate field"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.raw))
		req.Header.Set("Authorization", "Bearer "+f.tokens["outsider"])
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		f.handler.ServeHTTP(out, req)
		if out.Code != tc.status || !strings.Contains(out.Body.String(), tc.fragment) {
			t.Fatal(tc.path, out.Code, out.Body.String())
		}
	}
	collection := "/api/v1/workspaces/" + f.ws + "/vault/vaults"
	for _, path := range []string{"/", f.engine.home(), filepath.Dir(f.engine.home())} {
		out := f.request("editor", "POST", collection, map[string]any{"name": "Denied", "root_path": path})
		if out.Code != 403 {
			t.Fatal(path, out.Code, out.Body.String())
		}
	}
	out := f.request("editor", "GET", f.base+"/status/", nil)
	if out.Code != 404 {
		t.Fatal(out.Code)
	}
	out = f.request("editor", "POST", f.base+"/status", nil)
	if out.Code != 405 || out.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(out.Code, out.Header())
	}
	out = f.request("editor", "PATCH", f.base, map[string]any{"name": "Patched"})
	if out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	out = f.request("editor", "POST", f.base+"/rescan", nil)
	if out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	out = f.request("editor", "POST", f.base+"/okf/indexes", nil)
	if out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	out = f.request("editor", "DELETE", f.base, nil)
	if out.Code != 204 {
		t.Fatal(out.Code, out.Body.String())
	}
	if _, e := os.Stat(f.root); e != nil {
		t.Fatal(fmt.Errorf("unregister removed vault: %w", e))
	}
}

func TestSourceHTTPRevisionDetailRestoreAndAssetWire(t *testing.T) {
	f := httpFixture(t)
	for _, body := range []string{"# Before", "# After"} {
		out := f.request("editor", "PUT", f.base+"/note", map[string]any{"path": "history.md", "content": body})
		if out.Code != 200 {
			t.Fatal(out.Code, out.Body.String())
		}
	}
	out := f.request("viewer", "GET", f.base+"/history?path=history.md", nil)
	var rows []VaultRevision
	if err := json.Unmarshal(out.Body.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatal(out.Code, rows, err)
	}
	id := ""
	for _, row := range rows {
		if row.AfterHash == digest([]byte("# After")) {
			id = row.ID
		}
	}
	if id == "" {
		t.Fatal("edited revision not found")
	}
	out = f.request("viewer", "GET", f.base+"/history/"+id, nil)
	var detail VaultRevisionDetail
	if err := json.Unmarshal(out.Body.Bytes(), &detail); err != nil || out.Code != 200 {
		t.Fatal(out.Code, out.Body.String(), err)
	}
	// The detail is flattened on the wire; inspect the actual JSON rather than
	// using the marshal-only detail adapter to accidentally hide that shape.
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(out.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if _, ok := wire["revision"]; ok {
		t.Fatal("nested revision")
	}
	if string(wire["before"]) != `"# Before"` || string(wire["after"]) != `"# After"` {
		t.Fatal(string(out.Body.Bytes()))
	}
	restore := f.base + "/history/" + id + "/restore"
	body := map[string]any{"version": "before", "if_hash": digest([]byte("# After"))}
	if out = f.request("viewer", "POST", restore, body); out.Code != 403 {
		t.Fatal(out.Code, out.Body.String())
	}
	if out = f.request("editor", "POST", restore, body); out.Code != 204 {
		t.Fatal(out.Code, out.Body.String())
	}
	raw, err := os.ReadFile(filepath.Join(f.root, "history.md"))
	if err != nil || string(raw) != "# Before" {
		t.Fatal(string(raw), err)
	}
	expected, err := os.ReadFile(filepath.Join(f.root, "assets/arch.png"))
	if err != nil {
		t.Fatal(err)
	}
	out = f.request("viewer", "GET", f.base+"/asset?path=assets/arch.png", nil)
	if out.Code != 200 || !bytes.Equal(out.Body.Bytes(), expected) || out.Header().Get("Content-Type") != "image/png" || out.Header().Get("Cache-Control") != "private, max-age=60" {
		t.Fatal(out.Code, out.Header(), out.Body.String())
	}
	out = f.request("viewer", "GET", "/api/v1/workspaces/"+f.ws+"/vault/vaults", nil)
	if out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
}
func TestSourceHTTPSizeLimitedNoteKeepsFullSourceBytes(t *testing.T) {
	f := httpFixture(t)
	content := "# Large\n" + strings.Repeat("x", int(MaxFTSBytes))
	if err := os.WriteFile(filepath.Join(f.root, "large.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	idText := f.base[strings.LastIndexByte(f.base, '/')+1:]
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.engine.Scan(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	out := f.request("viewer", "GET", f.base+"/note?path=large.md", nil)
	if out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	var note NoteFull
	if err = json.Unmarshal(out.Body.Bytes(), &note); err != nil {
		t.Fatal(err)
	}
	if note.Raw != content || note.Meta.ContentIndexStatus != ContentSizeLimited || note.Meta.Hash != digest([]byte(content)) {
		t.Fatal("metadata-only indexing truncated served source", len(note.Raw), note.Meta.ContentIndexStatus)
	}
}

func TestSourceHTTPAllowHeaderRetainsMethodRegistrationOrder(t *testing.T) {
	f := httpFixture(t)
	for path, pair := range map[string][2]string{f.base: {"GET", "PATCH,DELETE"}, f.base + "/note": {"POST", "GET,HEAD,PUT,DELETE"}, "/api/v1/workspaces/" + f.ws + "/vault/vaults": {"PUT", "GET,HEAD,POST"}} {
		out := f.request("root", pair[0], path, nil)
		if out.Code != 405 || out.Header().Get("Allow") != pair[1] {
			t.Fatal(path, out.Code, out.Header().Get("Allow"), pair[1])
		}
	}
}
