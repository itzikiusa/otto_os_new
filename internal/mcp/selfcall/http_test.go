package selfcall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"strings"
	"sync"
	"testing"
)

func TestRunToolActualPrivateHTTPSourceHeadersMethodsAndBodies(t *testing.T) {
	var mu sync.Mutex
	seen := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-token" || r.Header.Get("X-Otto-Agent") != "mcp-outward" {
			t.Error("source credential/header missing")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if r.Method == http.MethodGet || r.Method == http.MethodDelete {
			if len(raw) != 0 || r.Header.Get("Content-Type") != "" {
				t.Error("source bodyless method acquired JSON body")
			}
		} else if r.Header.Get("Content-Type") != "application/json" {
			t.Error("source JSON content type missing")
		}
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		io.WriteString(w, `{"z_first":{"z_child":1,"a_child":2},"a_last":true}`)
	}))
	defer server.Close()
	cases := []struct {
		tool   string
		args   any
		method string
	}{
		{"list_issue_projects", map[string]any{"account_id": "a"}, "GET"},
		{"create_issue", map[string]any{"account_id": "a", "project_key": "P", "issue_type": "Task", "summary": "synthetic"}, "POST"},
		{"update_scheduled_task", map[string]any{"task_id": "t", "name": "synthetic"}, "PATCH"},
		{"delete_scheduled_task", map[string]any{"task_id": "t"}, "DELETE"},
	}
	for _, tc := range cases {
		got, err := RunTool(context.Background(), server.Client(), server.URL, "synthetic-token", tc.tool, tc.args)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := valuejson.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if tc.method == "DELETE" {
			if string(raw) != `{"ok":true}` {
				t.Fatal("empty204 not source success")
			}
		} else if string(raw) != `{"z_first":{"z_child":1,"a_child":2},"a_last":true}` {
			t.Fatal("source successful Value order lost")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != len(cases) {
		t.Fatal("not all actual methods delivered")
	}
}
func TestSelfCallActualHTTPResponseReadFailureIsNotSuccess(t *testing.T) {
	for _, status := range []int{200, 299, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(status)
				io.WriteString(w, `{"message":"partial"}`)
			}))
			defer server.Close()
			_, err := SelfGet(context.Background(), server.Client(), "synthetic", server.URL)
			var problem core.Error
			if !errors.As(err, &problem) || problem.Kind != core.Upstream {
				t.Fatalf("broken response became success: %v", err)
			}
			if status >= 200 && status < 300 {
				if status == 299 && !strings.HasPrefix(problem.Detail, "299 <unknown status code>:") {
					t.Fatal("source unknown status description changed")
				}
				if !strings.Contains(problem.Detail, "reading the response failed") {
					t.Fatal("source 2xx read error missing")
				}
			} else if problem.Detail != "500 Internal Server Error: " {
				t.Fatal("source non2xx partial body must be discarded")
			}
		})
	}
}
func TestRunToolTextTailUsesSourceUnicodeCharactersAndNoExtraBodyCap(t *testing.T) {
	text := "synthetic-old" + strings.Repeat("界", MaxTextChars)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, text) }))
	defer server.Close()
	value, err := RunTool(context.Background(), server.Client(), server.URL, "synthetic", "k8s_logs", map[string]any{"cluster_id": "c", "namespace": "n", "pod": "p"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := valuejson.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	want, err := valuejson.Marshal(map[string]any{"text": strings.Repeat("界", MaxTextChars), "truncated": true})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(want) {
		t.Fatal("source text tail/Unicode count changed")
	}
}

func TestSelfCallSourceTextDecodingAndUnlimitedLayerBody(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"lossy", append(append([]byte(`{"text":"`), 0xff, 0xfe, 0xe2, 0x82), []byte(`"}`)...), `{"text":"���"}`},
		{"BOM", append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"ok":true}`)...), `null`},
		{"malformed", []byte("synthetic non-json"), `null`},
		{"over-client-actor-cap", []byte(`{"text":"` + strings.Repeat("x", 1024*1024+7) + `"}`), `{"text":"` + strings.Repeat("x", 1024*1024+7) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json; charset=iso-8859-1")
				w.Write(tc.raw)
			}))
			defer server.Close()
			value, err := SelfGet(context.Background(), server.Client(), "synthetic", server.URL)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := valuejson.Marshal(value)
			if err != nil || string(raw) != tc.want {
				t.Fatal("source text decoding/body acceptance mismatch")
			}
		})
	}
}
func TestUpsertRequestPreservesOnlySourceFieldsThenReturnsActualMaskedRead(t *testing.T) {
	var mu sync.Mutex
	seen := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		n := len(seen)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("credential missing")
		}
		switch n {
		case 1:
			io.WriteString(w, `{"id":"old","headers":{"z_first":"synthetic","a_last":"synthetic"},"query":[],"body":"stored","auth":{"type":"stored-must-not-copy"},"environment_id":"must-not-copy"}`)
		case 2:
			raw, _ := io.ReadAll(r.Body)
			value, err := valuejson.DecodeOrdered(raw)
			if err != nil {
				t.Error(err)
				return
			}
			encoded, _ := valuejson.Marshal(value)
			if !strings.Contains(string(encoded), `"headers":{"z_first":"synthetic","a_last":"synthetic"}`) || !strings.Contains(string(encoded), `"body":null`) || strings.Contains(string(encoded), "must-not-copy") {
				t.Error("source merge whitelist/null precedence changed")
			}
			io.WriteString(w, `{"id":"saved-id","raw_secret":"synthetic-unmasked"}`)
		case 3:
			io.WriteString(w, `{"id":"saved-id","masked":true}`)
		default:
			t.Error("unexpected additional self-call")
			http.Error(w, "extra", 500)
		}
	}))
	defer server.Close()
	args, err := valuejson.DecodeOrdered([]byte(`{"workspace_id":"ws","request_id":"old","name":"synthetic","method":"GET","url":"https://example.test/","body":null}`))
	if err != nil {
		t.Fatal(err)
	}
	value, err := UpsertRequestPreserving(context.Background(), server.Client(), server.URL, "synthetic", args)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := valuejson.Marshal(value)
	if string(raw) != `{"id":"saved-id","masked":true}` {
		t.Fatal("raw upsert row escaped instead of actual masked re-read")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 || seen[0] != "GET /api/v1/workspaces/ws/api-client/requests/old" || seen[1] != "PATCH /api/v1/workspaces/ws/api-client/requests/old" || seen[2] != "GET /api/v1/workspaces/ws/api-client/requests/saved-id?shape=agent" {
		t.Fatal("source self-call sequence changed")
	}
}
