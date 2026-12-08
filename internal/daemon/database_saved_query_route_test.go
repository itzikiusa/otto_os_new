package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedConnectorsSavedRedisQueryAndMergedHistoryNormalProof(t *testing.T) {
	t.Parallel()
	const expectedSecret = "fixture-redis-secret"

	var authHits, getHits, writeHits atomic.Int32
	peer := testwire.Listen(t, func(c net.Conn) {
		r := bufio.NewReader(c)
		authed := false
		db := "0"
		bulk := func(s string) string { return fmt.Sprintf("$%d\r\n%s\r\n", len(s), s) }
		for {
			line, err := r.ReadString('\n')
			if err != nil || !strings.HasPrefix(line, "*") {
				return
			}
			n, err := strconv.Atoi(strings.TrimSpace(line[1:]))
			if err != nil || n < 1 || n > 64 {
				return
			}
			args := make([]string, n)
			for i := range args {
				line, err = r.ReadString('\n')
				if err != nil || !strings.HasPrefix(line, "$") {
					return
				}
				size, err := strconv.Atoi(strings.TrimSpace(line[1:]))
				if err != nil || size < 0 || size > 1<<20 {
					return
				}
				buf := make([]byte, size+2)
				if _, err = io.ReadFull(r, buf); err != nil {
					return
				}
				args[i] = string(buf[:size])
			}
			cmd := strings.ToUpper(args[0])
			var reply string
			switch cmd {
			case "AUTH":
				if len(args) == 2 && args[1] == expectedSecret {
					authed = true
					authHits.Add(1)
					reply = "+OK\r\n"
				} else {
					reply = "-WRONGPASS invalid password\r\n"
				}
			case "CLIENT":
				reply = "+OK\r\n"
			case "PING":
				if !authed {
					reply = "-NOAUTH Authentication required.\r\n"
				} else {
					reply = "+PONG\r\n"
				}
			case "SELECT":
				if !authed || len(args) < 2 {
					reply = "-NOAUTH Authentication required.\r\n"
				} else {
					db = args[1]
					reply = "+OK\r\n"
				}
			case "GET":
				if !authed || len(args) < 2 {
					reply = "-NOAUTH Authentication required.\r\n"
				} else {
					getHits.Add(1)
					reply = bulk("hello-db" + db + ":" + args[1])
				}
			case "SET":
				writeHits.Add(1)
				reply = "+OK\r\n"
			default:
				reply = "-ERR unsupported synthetic command\r\n"
			}
			if _, err := io.WriteString(c, reply); err != nil {
				return
			}
		}
	})

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "connectors-root", true)
	viewer, viewerToken := seedAccount(t, f, "connectors-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors Saved Query", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// Create saved Redis connection with secret reference via real HTTP route.
	createBody := fmt.Sprintf(`{"name":"Saved Redis ReadOnly","kind":"redis","params":{"host":"127.0.0.1","port":%d},"secret":%q,"read_only":true}`, peer.Port(), expectedSecret)
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), expectedSecret) {
		t.Fatalf("saved connection response disclosed raw secret: %s", w.Body.String())
	}
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if saved.ID == "" || saved.SecretRef == nil || !saved.ReadOnly {
		t.Fatalf("unexpected saved connection metadata: %+v", saved)
	}
	storedSecret, found, err := f.options.Secrets.Get(*saved.SecretRef)
	if err != nil || !found || storedSecret != expectedSecret {
		t.Fatalf("secret store did not retain connection secret reference: found=%v err=%v", found, err)
	}
	pol, err := access.NewResourceAccessRepo(f.store).GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil || pol.Mode != access.Enforced {
		t.Fatalf("new saved connection must keep enforced default policy: %+v err=%v", pol, err)
	}

	queryPath := "/api/v1/connections/" + saved.ID + "/db/query"
	mcpPath := "/api/v1/connections/" + saved.ID + "/db/mcp-query"

	// Authorization boundaries on saved read-only Redis query.
	status(t, call(t, handler, "POST", queryPath, `{"statement":"GET greeting","read_only":true}`, "", nil), 401)
	status(t, call(t, handler, "POST", queryPath, `{"statement":"GET greeting","read_only":true}`, viewerToken, nil), 404)
	if authHits.Load() != 0 || getHits.Load() != 0 {
		t.Fatalf("unauthorized callers reached peer: auth=%d get=%d", authHits.Load(), getHits.Load())
	}

	// Authorized saved read-only query resolves secret reference and authenticates to peer.
	w = call(t, handler, "POST", queryPath, `{"statement":"GET greeting","node":"kdb:3","read_only":true}`, rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "hello-db3:greeting") {
		t.Fatalf("unexpected query result: %s", w.Body.String())
	}
	if authHits.Load() < 1 || getHits.Load() != 1 {
		t.Fatalf("expected authenticated read hit on peer: auth=%d get=%d", authHits.Load(), getHits.Load())
	}

	// Read-only policy refuses write statement before touching peer.
	w = call(t, handler, "POST", queryPath, `{"statement":"SET greeting nope","node":"kdb:3","read_only":true}`, rootToken, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read_only:") || writeHits.Load() != 0 {
		t.Fatalf("expected read_only write refusal with 0 peer writes: %s writes=%d", w.Body.String(), writeHits.Load())
	}

	// Read-only MCP query route also runs through shared secret-backed driver and records history.
	w = call(t, handler, "POST", mcpPath, `{"statement":"GET second","node":"kdb:3"}`, rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "hello-db3:second") || !strings.Contains(w.Body.String(), `"masked":true`) {
		t.Fatalf("unexpected mcp-query result: %s", w.Body.String())
	}
	if getHits.Load() != 2 || writeHits.Load() != 0 {
		t.Fatalf("unexpected peer counts after mcp-query: get=%d writes=%d", getHits.Load(), writeHits.Load())
	}

	// Newly wired GET/HEAD /api/v1/db/history merged query history route.
	status(t, call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", "", nil), 401)
	status(t, call(t, handler, "GET", "/api/v1/db/history?limit=not-a-number", "", rootToken, nil), 400)
	status(t, call(t, handler, "GET", "/api/v1/db/history?limit=1&limit=2", "", rootToken, nil), 400)

	w = call(t, handler, "HEAD", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", rootToken, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatalf("HEAD /api/v1/db/history must return empty body, got %d bytes", w.Body.Len())
	}

	type historyCursor struct {
		BeforeCreatedAt string `json:"before_created_at"`
		BeforeID        string `json:"before_id"`
	}
	type historyResp struct {
		Items []struct {
			ID           string `json:"id"`
			ConnectionID string `json:"connection_id"`
			Statement    string `json:"statement"`
			ConnName     string `json:"connName"`
			OK           bool   `json:"ok"`
		} `json:"items"`
		Connections []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"connections"`
		NextCursor *historyCursor `json:"next_cursor"`
		Skipped    int            `json:"skipped"`
	}

	// Page 1 (limit=1, search=GET) over explicit connection_id.
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID)+"&search=GET&limit=1", "", rootToken, nil)
	status(t, w, 200)
	var page1 historyResp
	if err := json.Unmarshal(w.Body.Bytes(), &page1); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(page1.Items) != 1 || page1.Items[0].ConnName != "Saved Redis ReadOnly" || !page1.Items[0].OK || len(page1.Connections) != 1 || page1.Connections[0].ID != saved.ID || page1.Skipped != 0 || page1.NextCursor == nil {
		t.Fatalf("unexpected merged history page 1: %+v raw=%s", page1, w.Body.String())
	}

	// Page 2 using keyset cursor returns the remaining recorded query and no next_cursor.
	cursorURL := "/api/v1/db/history?connection_id=" + url.QueryEscape(saved.ID) +
		"&search=GET&limit=1&before_created_at=" + url.QueryEscape(page1.NextCursor.BeforeCreatedAt) +
		"&before_id=" + url.QueryEscape(page1.NextCursor.BeforeID)
	w = call(t, handler, "GET", cursorURL, "", rootToken, nil)
	status(t, w, 200)
	var page2 historyResp
	if err := json.Unmarshal(w.Body.Bytes(), &page2); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(page2.Items) != 1 || page2.NextCursor != nil || page2.Skipped != 0 {
		t.Fatalf("unexpected merged history page 2: %+v raw=%s", page2, w.Body.String())
	}
	seenStmts := map[string]bool{page1.Items[0].Statement: true, page2.Items[0].Statement: true}
	if !seenStmts["GET greeting"] || !seenStmts["GET second"] {
		t.Fatalf("paginated merged history missed recorded queries: %v", seenStmts)
	}

	// Workspace-scoped lookup returns owner's visible saved connection history; duplicate connection_ids dedupe.
	w = call(t, handler, "GET", "/api/v1/db/history?workspace_id="+url.QueryEscape(ws.ID), "", rootToken, nil)
	status(t, w, 200)
	var wsResp historyResp
	if err := json.Unmarshal(w.Body.Bytes(), &wsResp); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(wsResp.Items) != 2 || len(wsResp.Connections) != 1 || wsResp.Skipped != 0 {
		t.Fatalf("unexpected workspace merged history: %+v", wsResp)
	}

	w = call(t, handler, "GET", "/api/v1/db/history?connection_ids="+url.QueryEscape(saved.ID+","+saved.ID), "", rootToken, nil)
	status(t, w, 200)
	var dedupResp historyResp
	if err := json.Unmarshal(w.Body.Bytes(), &dedupResp); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(dedupResp.Connections) != 1 || len(dedupResp.Items) != 2 {
		t.Fatalf("unexpected connection_ids dedup response: %+v", dedupResp)
	}

	// Unauthorized workspace viewer gets skipped=1 and zero history/connection leakage.
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", viewerToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), "Saved Redis ReadOnly") || strings.Contains(w.Body.String(), "GET greeting") {
		t.Fatalf("unauthorized viewer received connection or history metadata: %s", w.Body.String())
	}
	var viewerResp historyResp
	if err := json.Unmarshal(w.Body.Bytes(), &viewerResp); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(viewerResp.Items) != 0 || len(viewerResp.Connections) != 0 || viewerResp.NextCursor != nil || viewerResp.Skipped != 1 {
		t.Fatalf("unexpected unauthorized viewer merged history response: %+v", viewerResp)
	}
}
