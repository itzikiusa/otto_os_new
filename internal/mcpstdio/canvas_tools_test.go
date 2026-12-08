package mcpstdio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestToolsCanvasSourceCreateAndUpdate(t *testing.T) {
	for _, mode := range []string{"create", "update"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				raw, _ := io.ReadAll(r.Body)
				if mode == "create" {
					if calls == 1 {
						want := `{"title":"Diagram","doc":{"type":"otto-canvas","version":1,"format":"excalidraw","source":"{\"type\":\"excalidraw\",\"version\":2,\"source\":\"otto\",\"elements\":[]}"},"section":"s"}`
						if r.Method != "POST" || r.URL.Path != "/api/v1/workspaces/ws/canvas/scenes" || string(raw) != want {
							t.Errorf("source create request %s %s %s", r.Method, r.URL, raw)
						}
						io.WriteString(w, `{"id":"scene","other":"not echoed"}`)
					} else {
						if r.URL.Path != "/api/v1/sessions/native-session/canvas-refs" || string(raw) != `{"scene_id":"scene"}` {
							t.Error("source attach changed")
						}
						w.WriteHeader(503)
					}
				} else {
					if calls == 1 {
						io.WriteString(w, `{"doc_json":"{\"format\":\"\",\"sketch\":null,\"unknown\":1}"}`)
					} else {
						if r.Method != "PUT" || r.URL.RequestURI() != "/api/v1/canvas/scenes/scene?summary=true" || string(raw) != `{"doc":{"type":"otto-canvas","version":1,"format":"","source":"graph","sketch":null}}` {
							t.Errorf("source update request %s %s %s", r.Method, r.URL, raw)
						}
						io.WriteString(w, `{"id":"scene"}`)
					}
				}
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			name, args, want := "canvas_create_scene", `{"title":"Diagram","format":"excalidraw","section":"s"}`, `{"scene_id":"scene","workspace_id":"ws"}`
			if mode == "update" {
				name, args, want = "canvas_update_scene", `{"scene_id":"scene","source":"graph"}`, `{"ok":true,"format":""}`
			}
			v, _, err := toolsRunCanvas(context.Background(), h, name, toolsValue(t, args))
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := orderedjson.Marshal(v)
			if string(raw) != want || calls != 2 {
				t.Fatalf("source result %s calls%d", raw, calls)
			}
		})
	}
}
func TestToolsCanvasWorkbenchExistingAndCreate(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "create", true: "existing"}[existing], func(t *testing.T) {
			calls := 0
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				raw, _ := io.ReadAll(r.Body)
				if calls == 1 {
					if existing {
						io.WriteString(w, `[{"id":"doc","name":"Scratch"}]`)
					} else {
						io.WriteString(w, `[]`)
					}
					return
				}
				want := `{"name":"Scratch","content":"","scope":null,"language":"text"}`
				method := "POST"
				if existing {
					want = `{"content":"","checkpoint":true,"language":"text"}`
					method = "PATCH"
				}
				if r.Method != method || string(raw) != want {
					t.Errorf("source workbench write %s %s", r.Method, raw)
				}
				io.WriteString(w, `{"id":"doc","content":"echo","name":"Scratch","tail":1}`)
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			v, _, err := toolsRunCanvas(context.Background(), h, "workbench_write", toolsValue(t, `{"name":"Scratch","content":"","language":"text"}`))
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := orderedjson.Marshal(v)
			want := `{"ok":true,"created":true,"doc":{"id":"doc","tail":1,"name":"Scratch"}}`
			if existing {
				want = `{"ok":true,"created":false,"doc":{"id":"doc","content":"echo","name":"Scratch","tail":1}}`
			}
			if string(raw) != want {
				t.Fatalf("source swap-remove result %s", raw)
			}
		})
	}
}
func TestToolsCanvasWorkbenchHistoryAndTaskDrop(t *testing.T) {
	for _, response := range []string{`{"id":"doc"}`, `null`, `[]`} {
		t.Run(response, func(t *testing.T) {
			calls := 0
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					if strings.Contains(r.URL.Path, "/revisions/") {
						t.Error("float/string revision accepted")
					}
					io.WriteString(w, response)
					return
				}
				if r.URL.RequestURI() != "/api/v1/workspaces/ws/workbench/docs/doc/revisions?limit=1&before_seq=-2" {
					t.Error(r.URL.RequestURI())
				}
				io.WriteString(w, `[{"seq":9}]`)
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			v, _, err := toolsRunCanvas(context.Background(), h, "workbench_get", toolsValue(t, `{"doc_id":"doc","revision":"4","history":true,"history_limit":0,"before_seq":-2}`))
			if response == `[]` {
				if !isSourceTaskDrop(err) {
					t.Fatalf("source indexing task-drop missing: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := orderedjson.Marshal(v)
			if !strings.Contains(string(raw), `"next_before_seq":9,"revisions":[{"seq":9}]`) {
				t.Fatal(string(raw))
			}
		})
	}
}
func TestToolsCanvasSourceValidationAndReads(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/workspaces/other/canvas/scenes" {
			io.WriteString(w, `[]`)
			return
		}
		if r.URL.Path == "/api/v1/canvas/scenes/s" {
			io.WriteString(w, `{"id":"s"}`)
			return
		}
		io.WriteString(w, `[{"name":"ÉCHO"},{"name":"other"}]`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	for _, tc := range []struct{ name, args, want string }{
		{"canvas_list_scenes", `{"workspace_id":"other"}`, `{"workspace_id":"other","scenes":[]}`},
		{"canvas_get_scene", `{"scene_id":"s"}`, `{"scene_id":"s","scene":{"id":"s"}}`},
		{"workbench_list", `{"query":"écho","trash":true}`, `{"workspace_id":"ws","docs":[{"name":"ÉCHO"}]}`},
	} {
		v, _, err := toolsRunCanvas(context.Background(), h, tc.name, toolsValue(t, tc.args))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := orderedjson.Marshal(v)
		if string(raw) != tc.want {
			t.Fatal(string(raw))
		}
	}
	for _, tc := range []struct{ name, args, want string }{
		{"canvas_list_scenes", `{"workspace_id":null}`, "argument `workspace_id` must be a string"},
		{"canvas_create_scene", `{"title":"t","format":"svg"}`, "invalid format `svg` — must be one of: mermaid | d2 | excalidraw"},
		{"workbench_write", `{"content":null}`, "argument `content` must be a string"},
	} {
		_, _, err := toolsRunCanvas(context.Background(), h, tc.name, toolsValue(t, tc.args))
		if err == nil || err.Error() != tc.want {
			t.Fatal(err)
		}
	}
}

func TestToolsCanvasWorkbenchUnicodeLowercaseExpansion(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"name":"ΟΣ"},{"name":"İSTANBUL"}]`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	for _, query := range []string{"ος", "i\u0307stanbul"} {
		args := serverObject(orderedjson.Entry{Key: "query", Value: query})
		value, _, err := toolsRunCanvas(context.Background(), h, "workbench_list", args)
		if err != nil {
			t.Fatal(err)
		}
		docs, _ := serverValue(value, "docs").([]any)
		if len(docs) != 1 {
			t.Fatal("source Unicode lowercase context/expansion lost")
		}
	}
}
