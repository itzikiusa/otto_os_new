package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"

	"otto/internal/access"
	"otto/internal/lsp"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedGoFindUsagesBorrowsOneOpenDocumentLease(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gopls"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(root, "first.go"), filepath.Join(root, "second.go")
	escape := filepath.Join(t.TempDir(), "outside.go")
	saved := "package fixture\r\nvar saved = 1\r\n"
	for _, path := range []string{first, second, escape} {
		if err := os.WriteFile(path, []byte(saved), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fileURI := func(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }
	var starts, initializes, opens, closes, requests, definitions, implementations atomic.Int64
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Environment = []string{"PATH=" + bin}
		options.LSP = &LSPAdapters{Spawn: func(_ context.Context, key lsp.PoolKey, command string, _ []string) (lsp.ServerIO, error) {
			starts.Add(1)
			if key.Root != root || key.Lang != "go" || command != filepath.Join(bin, "gopls") {
				t.Error("references escaped the existing Go pool registry")
			}
			host, language := net.Pipe()
			joined := make(chan struct{})
			go func() {
				defer close(joined)
				defer language.Close()
				reader := bufio.NewReader(language)
				for {
					frame, err := lsp.ReadMessage(reader)
					if err != nil {
						return
					}
					var message struct {
						ID     json.RawMessage
						Method string
						Params struct {
							TextDocument struct{ URI string }
							Position     struct{ Line, Character uint32 }
							Context      *struct{ IncludeDeclaration bool }
						}
					}
					if err := json.Unmarshal(frame, &message); err != nil {
						t.Error(err)
						return
					}
					var reply any
					switch message.Method {
					case "initialize":
						initializes.Add(1)
						reply = map[string]any{"id": message.ID, "result": map[string]any{
							"capabilities": map[string]any{
								"referencesProvider": true, "definitionProvider": map[string]any{}, "implementationProvider": true,
							},
						}}
					case "textDocument/didOpen":
						opens.Add(1)
						reply = map[string]any{"method": "textDocument/publishDiagnostics", "params": map[string]any{
							"uri": message.Params.TextDocument.URI, "diagnostics": []any{},
						}}
					case "textDocument/didClose":
						closes.Add(1)
					case "textDocument/references":
						requests.Add(1)
						if message.Params.TextDocument.URI != fileURI(first) || message.Params.Position.Line != 1 ||
							message.Params.Position.Character != 3 || message.Params.Context == nil || !message.Params.Context.IncludeDeclaration {
							t.Error("ordinary Go reference query changed effective LSP coordinates")
						}
						location := func(path string) map[string]any {
							return map[string]any{"uri": fileURI(path), "range": map[string]any{
								"start": map[string]any{"line": 1, "character": 3},
								"end":   map[string]any{"line": 1, "character": 8},
							}}
						}
						reply = map[string]any{"id": message.ID, "result": []any{location(first), location(second), location(escape)}}
					case "textDocument/definition":
						n := definitions.Add(1)
						if message.Params.TextDocument.URI != fileURI(first) || message.Params.Position.Line != 1 ||
							message.Params.Position.Character != 3 || (message.Params.Context != nil && message.Params.Context.IncludeDeclaration) {
							t.Error("ordinary definition changed the existing LSP position or used references context")
						}
						cursor := map[string]any{"start": map[string]any{"line": 3, "character": 7}}
						var result any = map[string]any{"uri": fileURI(second), "range": cursor}
						if n == 2 {
							result = []any{
								map[string]any{"targetUri": fileURI(escape), "targetSelectionRange": cursor},
								map[string]any{"targetUri": fileURI(second), "targetSelectionRange": cursor},
							}
						}
						reply = map[string]any{"id": message.ID, "result": result}
					case "textDocument/implementation":
						n := implementations.Add(1)
						if message.Params.TextDocument.URI != fileURI(first) || message.Params.Position.Line != 1 ||
							message.Params.Position.Character != 3 || message.Params.Context != nil {
							t.Error("ordinary implementation query changed the LSP position or sent references context")
						}
						var result any
						if n == 1 {
							link := func(path string) map[string]any {
								return map[string]any{"targetUri": fileURI(path), "targetSelectionRange": map[string]any{
									"start": map[string]any{"line": 4, "character": 6},
								}}
							}
							result = []any{link(escape), link(second)}
						}
						reply = map[string]any{"id": message.ID, "result": result}
					case "textDocument/didChange", "textDocument/didSave":
						t.Error("document lookup changed the editor's open document")
					case "shutdown":
						reply = map[string]any{"id": message.ID, "result": nil}
					}
					if reply != nil {
						body, _ := json.Marshal(reply)
						if lsp.WriteMessage(language, body) != nil {
							return
						}
					}
				}
			}()
			return lsp.ServerIO{Reader: host, Writer: host, Close: func(ctx context.Context) error {
				host.Close()
				language.Close()
				select {
				case <-joined:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}}, nil
		}}
	})
	owner, token := seedAccount(t, f, "find-usage-owner", false)
	viewer, viewToken := seedAccount(t, f, "find-usage-viewer", false)
	outsider, outsideToken := seedAccount(t, f, "find-usage-outsider", false)
	member, memberToken := seedAccount(t, f, "find-usage-other-member", false)
	grants := access.NewGrantsRepo(f.store)
	for _, id := range []string{owner.ID, outsider.ID, member.ID} {
		if err := grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	workspacesService := workspaces.New(f.store)
	workspace, err := workspacesService.Create(ctx, "private Go references", root, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{viewer.ID, member.ID} {
		if err := workspacesService.SetMember(ctx, workspace.ID, id, workspaces.Viewer); err != nil {
			t.Fatal(err)
		}
	}
	const route = "/api/v1/ide/lsp/references"
	const definitionRoute = "/api/v1/ide/lsp/definition"
	const implementationRoute = "/api/v1/ide/lsp/implementation"
	body, err := json.Marshal(map[string]any{
		"target": map[string]any{"kind": "local", "root": root, "workspace_id": workspace.ID},
		"path":   "first.go", "line": 2, "character": 4, "symbol": "saved", "content": "unsaved text is not injected",
	})
	if err != nil {
		t.Fatal(err)
	}
	implementationBody, err := json.Marshal(map[string]any{
		"target": map[string]any{"kind": "local", "root": root, "workspace_id": workspace.ID, "additional_roots": []string{}},
		"path":   first, "line": 2, "column": 4, "symbol": "saved", "content": saved,
	})
	if err != nil {
		t.Fatal(err)
	}
	query := func(path, credential string, expected int) map[string]any {
		requestBody := body
		if path == implementationRoute {
			requestBody = implementationBody
		}
		r := call(t, f.app.handler, "POST", path, string(requestBody), credential, nil)
		status(t, r, expected)
		return jsonBody(t, r)
	}
	lookup := func(credential string, expected int) map[string]any {
		return query(route, credential, expected)
	}
	lookup("", 401)
	lookup(viewToken, 403)
	lookup(outsideToken, 403)
	if cold := lookup(token, 503); cold["code"] != "server_unavailable" {
		t.Fatal(cold)
	}
	query(definitionRoute, "", 401)
	query(definitionRoute, viewToken, 403)
	query(definitionRoute, outsideToken, 403)
	if cold := query(definitionRoute, token, 503); cold["code"] != "server_unavailable" {
		t.Fatal(cold)
	}
	query(implementationRoute, "", 401)
	query(implementationRoute, viewToken, 403)
	query(implementationRoute, outsideToken, 403)
	if cold := query(implementationRoute, token, 503); cold["code"] != "server_unavailable" {
		t.Fatal(cold)
	}
	if starts.Load() != 0 {
		t.Fatal("cold Find Usages started a language server")
	}

	socket, _ := lspAppMemorySocket(t, f.app.handler, "/ws/lsp?lang=go&root="+url.QueryEscape(root), token)
	open := func(message any, expectsReply bool) {
		t.Helper()
		raw, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		if err := socket.WriteMessage(ws.TextMessage, raw); err != nil {
			t.Fatal(err)
		}
		if expectsReply {
			if err := socket.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := socket.ReadMessage(); err != nil {
				t.Fatal(err)
			}
		}
	}
	open(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"rootUri": fileURI(root)}}, true)
	open(map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}}, false)
	for _, path := range []string{first, second} {
		open(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": map[string]any{
			"textDocument": map[string]any{"uri": fileURI(path), "languageId": "go", "version": 1, "text": "package fixture\n"},
		}}, true)
	}
	// The same project access cannot borrow a different actor’s open lease.
	if other := lookup(memberToken, 503); other["code"] != "server_unavailable" {
		t.Fatal(other)
	}
	result := lookup(token, 200)
	locations, ok := result["locations"].([]any)
	if !ok || len(locations) != 2 || result["symbol"] != "saved" || result["source"] != "lsp" {
		t.Fatalf("invalid scoped references: %#v", result)
	}
	for i, path := range []string{first, second} {
		loc := locations[i].(map[string]any)
		if loc["path"] != path || loc["line"] != float64(2) || loc["column"] != float64(4) || loc["preview"] != "" {
			t.Fatal(loc)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != saved {
			t.Fatal("Find Usages changed saved bytes", err)
		}
	}
	query(definitionRoute, memberToken, 503)
	for _, shape := range []string{"Location", "LocationLink array"} {
		definition := query(definitionRoute, token, 200)
		locations, ok := definition["locations"].([]any)
		if definition["symbol"] != "saved" || !ok || len(locations) != 1 {
			t.Fatalf("%s returned the wrong definition result: %v", shape, definition)
		}
		hit := locations[0].(map[string]any)
		if hit["path"] != second || hit["line"] != float64(4) || hit["column"] != float64(8) || hit["preview"] != "" {
			t.Fatalf("%s produced an invalid navigation destination: %v", shape, hit)
		}
	}
	for _, name := range []string{first, second} {
		if data, err := os.ReadFile(name); err != nil || string(data) != saved {
			t.Fatalf("definition changed an ordinary saved file: %v", err)
		}
	}
	query(implementationRoute, memberToken, 503)
	implementation := query(implementationRoute, token, 200)
	locations, ok = implementation["locations"].([]any)
	if implementation["symbol"] != "saved" || implementation["source"] != "lsp" || !ok || len(locations) != 1 {
		t.Fatalf("invalid scoped implementation result: %#v", implementation)
	}
	hit := locations[0].(map[string]any)
	if hit["path"] != second || hit["line"] != float64(5) || hit["column"] != float64(7) || hit["preview"] != "" {
		t.Fatalf("LocationLink produced an invalid implementation destination: %v", hit)
	}
	empty := query(implementationRoute, token, 200)
	if locations, ok := empty["locations"].([]any); !ok || len(locations) != 0 {
		t.Fatalf("null implementation response did not return an empty list: %#v", empty)
	}
	if implementations.Load() != 2 {
		t.Fatalf("implementation must issue exactly one RPC per admitted action: %d", implementations.Load())
	}
	for _, name := range []string{first, second, escape} {
		if data, err := os.ReadFile(name); err != nil || string(data) != saved {
			t.Fatalf("implementation changed saved bytes: %v", err)
		}
	}
	if definitions.Load() != 2 {
		t.Fatalf("definition must issue exactly one RPC per action: %d", definitions.Load())
	}
	if starts.Load() != 1 || initializes.Load() != 1 || opens.Load() != 2 || closes.Load() != 0 || requests.Load() != 1 {
		t.Fatalf("Find Usages changed lease: starts=%d init=%d open=%d close=%d refs=%d",
			starts.Load(), initializes.Load(), opens.Load(), closes.Load(), requests.Load())
	}
}
