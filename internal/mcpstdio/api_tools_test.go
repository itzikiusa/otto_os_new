package mcpstdio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func TestToolsAPIActualReadResolutionAndHistory(t *testing.T) {
	cases := []struct {
		name, args string
		paths      []string
		responses  []string
	}{
		{"otto_api_list", `{"q":"name","collection_id":"c","kind":"requests"}`, []string{"/overview?q=name&collection_id=c&kind=requests"}, []string{`{"requests":[]}`}},
		{"otto_api_get_request", `{"request_id":"Login"}`, []string{"/overview?kind=requests&q=Login", "/requests/r1?shape=agent"}, []string{`{"requests":[{"id":"r1","name":"LOGIN"}]}`, `{"id":"r1"}`}},
		{"otto_api_get_request", `{"name":"unknown"}`, []string{"/overview?kind=requests&q=unknown", "/requests/unknown?shape=agent"}, []string{`{"requests":[]}`, `{"id":"unknown"}`}},
		{"otto_api_history", `{"id":"history"}`, []string{"/history/history"}, []string{`{"id":"history"}`}},
		{"otto_api_history", `{"summary":false}`, []string{"/history?limit=25"}, []string{`[]`}},
		{"otto_api_history", `{"limit":999,"request_id":"Login","status":200,"source":"agent"}`, []string{"/overview?kind=requests&q=Login", "/history/summaries?limit=100&status=200&request_id=r1&source=agent"}, []string{`{"requests":[{"id":"r1","name":"Login"}]}`, `[]`}},
	}
	for _, tc := range cases {
		t.Run(tc.name+tc.args, func(t *testing.T) {
			calls := 0
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := calls
				calls++
				if i >= len(tc.paths) {
					t.Error("unexpected request")
					w.WriteHeader(500)
					return
				}
				if i < len(tc.paths)-1 {
					if r.Method != "GET" || r.URL.RequestURI() != "/api/v1/workspaces/ws/api-client"+tc.paths[i] {
						t.Error("reference resolution changed", r.Method, r.URL.RequestURI())
					}
					io.WriteString(w, tc.responses[i])
					return
				}
				raw, _ := io.ReadAll(r.Body)
				request := toolsValue(t, string(raw))
				short := strings.TrimPrefix(tc.name, "otto_")
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/mcp/otto-tools/invoke" || serverString(request, "tool") != "otto."+short {
					t.Error("API read bypassed canonical authority", r.Method, r.URL)
				}
				arguments := serverValue(request, "arguments")
				if serverString(arguments, "workspace_id") != "ws" {
					t.Error("implicit workspace lost")
				}
				route, err := outward.RouteFor(short, arguments)
				if err != nil || route.Method != "GET" || route.Path != "/api/v1/workspaces/ws/api-client"+tc.paths[i] {
					t.Errorf("native read target/filter contract changed: %v %+v", err, route)
				}
				// This fixture verifies adapter transport and reply shape, not policy.
				io.WriteString(w, `{"decision":"allowed","executed":true,"content":`+tc.responses[i]+`}`)
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			value, _, err := toolsRunAPI(context.Background(), h, tc.name, toolsValue(t, tc.args))
			if err != nil || calls != len(tc.paths) {
				t.Fatalf("source API read calls%d err%v", calls, err)
			}
			if !reflect.DeepEqual(normalizedCatalogShape(t, value), normalizedCatalogShape(t, toolsValue(t, tc.responses[len(tc.responses)-1]))) {
				t.Fatal("successful canonical read lost its original native payload", value)
			}
		})
	}
}
func TestToolsAPIExecuteGovernedAndEnvironmentLookup(t *testing.T) {
	calls := 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		switch calls {
		case 1:
			if !strings.HasSuffix(r.URL.RequestURI(), "/overview?kind=requests&q=Login") {
				t.Error(r.URL)
			}
			io.WriteString(w, `{"requests":[{"name":"Login","id":"r"}]}`)
		case 2:
			if !strings.HasSuffix(r.URL.Path, "/environments") {
				t.Error(r.URL)
			}
			io.WriteString(w, `[]`)
		case 3:
			if !strings.HasSuffix(r.URL.RequestURI(), "/overview?kind=environments&q=Stage") {
				t.Error(r.URL)
			}
			io.WriteString(w, `{"environments":[{"name":"STAGE","id":"env"}]}`)
		case 4:
			want := `{"tool":"otto.api_execute","arguments":{"workspace_id":"ws","request_id":"r","environment_id":"env","vars":{"x":"value"},"timeout_ms":"60001","confirm":true},"wait_seconds":15}`
			if r.URL.Path != "/api/v1/mcp/otto-tools/invoke" || string(raw) != want {
				t.Errorf("governed source request %s %s", r.URL, raw)
			}
			io.WriteString(w, `{"decision":"allow","executed":true,"content":{"status":200}}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	v, _, err := toolsRunAPI(context.Background(), h, "otto_api_execute", toolsValue(t, `{"request_id":"Login","environment_id":"Stage","environment":"ignored","vars":{"x":"value"},"timeout_ms":"60001","confirm":true}`))
	if err != nil || calls != 4 {
		t.Fatalf("calls%d %v", calls, err)
	}
	raw, _ := orderedjson.Marshal(v)
	if string(raw) != `{"status":200}` {
		t.Fatal(string(raw))
	}
	// Invalid override refuses before the request-name lookup.
	_, _, err = toolsRunAPI(context.Background(), h, "otto_api_execute", toolsValue(t, `{"vars":{"x":"{{nested}}"}}`))
	if err == nil || calls != 4 {
		t.Fatal("vars were not validated before HTTP")
	}
}

// Stored/curl/explicit/docs/secret/collection behavior moved into approved
// execution. TestApprovedUpsertRetainsNativeUpdateSemantics exercises the real
// helper and retains those assertions. This test verifies complete CLI intent
// and masked result transport; its synthetic envelope is not policy evidence.
func TestToolsAPIUpsertRetainsStoredAndCreatesCollection(t *testing.T) {
	calls := 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		request := toolsValue(t, string(raw))
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/mcp/otto-tools/invoke" || serverString(request, "tool") != "otto.api_upsert_request" {
			t.Error("upsert performed a direct write before canonical authority")
		}
		want := toolsValue(t, `{"request_id":"Old","name":"Renamed","curl":"curl -X PUT /curl","url":"/explicit","collection_name":"New","docs_md":"Docs","workspace_id":"ws"}`)
		if !reflect.DeepEqual(normalizedCatalogShape(t, serverValue(request, "arguments")), normalizedCatalogShape(t, want)) {
			t.Errorf("native update intent was truncated: %s", raw)
		}
		io.WriteString(w, `{"decision":"allowed","executed":true,"content":{"id":"saved","name":"Renamed"}}`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	value, _, err := toolsRunAPI(context.Background(), h, "otto_api_upsert_request", toolsValue(t, `{"request_id":"Old","name":"Renamed","curl":"curl -X PUT /curl","url":"/explicit","collection_name":"New","docs_md":"Docs"}`))
	if err != nil || calls != 1 {
		t.Fatalf("canonical upsert calls=%d err=%v", calls, err)
	}
	raw, _ := orderedjson.Marshal(value)
	if string(raw) != `{"id":"saved","name":"Renamed"}` {
		t.Fatal("raw stored/saved payload echoed or successful payload lost", string(raw))
	}
}
func TestToolsAPIReadsRejectGovernedDenialWithoutRawFallback(t *testing.T) {
	for _, name := range []string{"otto_api_list", "otto_api_get_request", "otto_api_history"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/mcp/otto-tools/invoke" {
					t.Error("governed denial caused raw API fallback", r.URL)
				}
				io.WriteString(w, `{"decision":"denied","executed":false,"reason":"fixture denial"}`)
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			_, _, err := toolsRunAPI(context.Background(), h, name, toolsValue(t, `{"request_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV","id":"history"}`))
			if err == nil || !strings.Contains(err.Error(), "fixture denial") || calls != 1 {
				t.Fatalf("denied native read succeeded/fell back: calls=%d err=%v", calls, err)
			}
		})
	}
}
func TestToolsAPIGovernedResultSourcePrecedence(t *testing.T) {
	for _, tc := range []struct{ raw, want, err string }{
		{`{"decision":"denied","executed":true,"content":null}`, `null`, ""},
		{`{"decision":"pending_approval","approval_id":"a"}`, `{"decision":"pending_approval","approval_id":"a"}`, ""},
		{`{"decision":"denied"}`, "", "api_execute denied: refused by policy"},
		{`{"executed":true,"is_error":true,"content":{"error":"exact"}}`, "", "exact"},
		{`{"z":1,"a":2}`, "", `api_execute failed: {"z":1,"a":2}`},
	} {
		v, err := toolsGovernedNativeResult("api_execute", toolsValue(t, tc.raw))
		if tc.err != "" {
			if err == nil || err.Error() != tc.err {
				t.Fatal(err)
			}
		} else {
			raw, _ := orderedjson.Marshal(v)
			if err != nil || string(raw) != tc.want {
				t.Fatalf("source envelope %s %v", raw, err)
			}
		}
	}
}

func TestToolsAPIUnknownNameDoesNotRequireWorkspace(t *testing.T) {
	_, _, err := toolsRunAPI(context.Background(), &toolsHTTP{}, "unknown", toolsValue(t, `{}`))
	if err == nil || err.Error() != "unknown tool `unknown`" {
		t.Fatal(err)
	}
}
