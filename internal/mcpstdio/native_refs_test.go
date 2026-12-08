package mcpstdio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"otto/internal/orderedjson"
)

func toolsValue(t *testing.T, raw string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestToolsRefsSourceNamesSoleIssueAndDirectory(t *testing.T) {
	for _, tc := range []struct {
		name, args, arg, kind string
		reference             *string
		count                 int
	}{
		{"otto_db_query", `{"connection_id":"01KZTKNK3Z8N6VD9Q0MTDQSJ3V"}`, "", "", nil, 0},
		{"otto_db_query", `{"connection_id":"GROOVE_SINATRA_STG"}`, "connection_id", "connection", ptrString("GROOVE_SINATRA_STG"), 1},
		{"otto_search_issues", `{"query":"x"}`, "account_id", "issue_account", nil, 1},
		{"otto_list_sessions", `{"workspace_id":" Casino "}`, "workspace_id", "workspace", ptrString("Casino"), 1},
		{"otto_vault_read", `{"vault_id":1,"path":"a.md"}`, "", "", nil, 0},
		{"otto_vault_read", `{"vault_id":1.0,"path":"a.md"}`, "vault_id", "vault", ptrString("1.0"), 1},
		{"otto_vault_read", `{"vault_id":"Platform Docs"}`, "vault_id", "vault", ptrString("Platform Docs"), 1},
		{"k8s_top", `{"cluster_id":"AWS STG"}`, "cluster_id", "k8s_cluster", ptrString("AWS STG"), 1},
	} {
		plan, err := toolsNativeRefPlan(tc.name, toolsValue(t, tc.args))
		if err != nil {
			t.Fatal(err)
		}
		if len(plan) != tc.count {
			t.Fatalf("%s plans%d want%d", tc.name, len(plan), tc.count)
		}
		if len(plan) > 0 {
			want := nativeReference{argument: tc.arg, kind: tc.kind, reference: tc.reference}
			if !reflect.DeepEqual(plan[0], want) {
				t.Fatalf("%s reference changed", tc.name)
			}
		}
	}
	if got := toolsDirectoryPath("connection", toolsValue(t, `{}`), ptrString("ws1")); got != "/refs/directory?kind=connection&prefer_workspace_id=ws1" {
		t.Fatal(got)
	}
	if got := toolsDirectoryPath("workflow", toolsValue(t, `{"workspace_id":"ws2"}`), nil); got != "/refs/directory?kind=workflow&workspace_id=ws2" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ raw, want string }{
		{`{}`, "/git/repos/resolve"}, {`{"repo_id":"team/games_management"}`, "/git/repos/resolve?ref=team%2Fgames_management"},
		{`{"repo_id":"promotions","workspace_id":"ws-b"}`, "/git/repos/resolve?ref=promotions&workspace_id=ws-b"},
	} {
		if got := toolsResolveRepoPath(toolsValue(t, tc.raw)); got != tc.want {
			t.Fatal(got)
		}
	}
}
func TestToolsRefsActualPrivateResolutionAndHTTPFailure(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.RequestURI())
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer synthetic-session" || r.Header.Get("X-Otto-Session") != "native-session" {
			t.Error("reference credential changed")
		}
		if r.URL.Query().Get("kind") == "workspace" {
			io.WriteString(w, `{"id":"01ARZ3NDEKTSV4RRFFQ69G5FAV"}`)
		} else {
			io.WriteString(w, `{"id":"+42"}`)
		}
	}))
	defer server.Close()
	h := privateToolsHTTP(t, server)
	h.creds.workspaceID = ptrString("preferred")
	args := toolsValue(t, `{"z_first":1.0,"workspace_id":"Team A","vault_id":"Docs","path":"a.md"}`)
	value, err := toolsResolveNativeRefs(context.Background(), h, "otto_vault_read", args)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := orderedjson.Marshal(value)
	if string(raw) != `{"z_first":1.0,"workspace_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV","vault_id":42,"path":"a.md"}` {
		t.Fatalf("synthetic resolved payload=%s", raw)
	}
	if serverString(args, "vault_id") != "Docs" {
		t.Fatal("resolver mutated borrowed input")
	}
	mu.Lock()
	seen := append([]string(nil), paths...)
	mu.Unlock()
	want := []string{"/api/v1/refs/resolve?kind=workspace&arg=workspace_id&ref=Team%20A&prefer_workspace_id=preferred", "/api/v1/refs/resolve?kind=vault&arg=vault_id&ref=Docs&prefer_workspace_id=preferred"}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("synthetic paths=%v", seen)
	}
	unavailable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		io.WriteString(w, `{"message":"pick a source candidate"}`)
	}))
	failure := privateToolsHTTP(t, unavailable)
	if _, err := toolsResolveNativeRefs(context.Background(), failure, "otto_vault_read", args); err == nil || !strings.Contains(err.Error(), "pick a source candidate") {
		t.Fatalf("real HTTP refusal=%v", err)
	}
	unavailable.Close()
	if value, err := toolsResolveNativeRefs(context.Background(), failure, "otto_vault_read", args); err != nil || value != nil {
		t.Fatalf("unreachable must preserve source pass-through; got%v err%v", value, err)
	}
}

func TestToolsRefsRepositoryPrivateLookupAndSourceTaskDrop(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		drop bool
	}{
		{`{"repo_id":"team/web","workspace_id":"filter","z":1.0}`, false},
		{`null`, false}, {`[]`, true}, {`1`, true}, {`true`, true}, {`"text"`, true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if !strings.HasPrefix(r.URL.Path, "/api/v1/git/repos/resolve") {
					t.Error("wrong repo route")
				}
				io.WriteString(w, `{"repo":{"id":"canonical-repo"}}`)
			}))
			defer server.Close()
			args := toolsValue(t, tc.raw)
			value, err := toolsResolveRepoArg(context.Background(), privateToolsHTTP(t, server), args)
			if tc.drop {
				if !isSourceTaskDrop(err) {
					t.Fatalf("exact source task failure=%v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if serverString(value, "repo_id") != "canonical-repo" {
					t.Fatal("resolved repo missing")
				}
				if tc.raw == `null` {
					object, ok := value.(*orderedjson.Object)
					if !ok || object.Len() != 1 {
						t.Fatal("source Null must promote to object")
					}
				} else {
					if serverString(args, "repo_id") != "team/web" {
						t.Fatal("mutated borrowed args")
					}
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("source lookup must precede indexing, calls=%d", calls.Load())
			}
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `{"message":"real repo authority refused"}`)
	}))
	defer server.Close()
	_, err := toolsResolveRepoArg(context.Background(), privateToolsHTTP(t, server), toolsValue(t, `[]`))
	if err == nil || isSourceTaskDrop(err) || !strings.Contains(err.Error(), "real repo authority refused") {
		t.Fatalf("lookup failure must precede source task drop: %v", err)
	}
}
