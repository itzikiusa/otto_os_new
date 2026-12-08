package mcpstdio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/orderedjson"
	"strings"
	"testing"
	"time"
)

func TestToolsBrowserNavigationRollbackAndTitle(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failed-fetch"}[fail], func(t *testing.T) {
			methods := []string{}
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.Method)
				raw, _ := io.ReadAll(r.Body)
				switch r.Method {
				case "POST":
					if r.URL.Path != "/api/v1/workspaces/ws/browser/tabs" || string(raw) != `{"url":"https://public.example/path"}` {
						t.Error("create request changed")
					}
					io.WriteString(w, `{"id":"tab"}`)
				case "PATCH":
					if r.URL.Path != "/api/v1/browser/tabs/tab" {
						t.Error(r.URL.Path)
					}
					if fail {
						w.WriteHeader(403)
						io.WriteString(w, `{"message":"synthetic refusal"}`)
					} else {
						io.WriteString(w, `{"title":null,"html":"never echoed"}`)
					}
				case "DELETE":
					w.WriteHeader(503)
				}
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			value, _, err := toolsRunBrowser(context.Background(), h, "browser_navigate", toolsValue(t, `{"url":"https://public.example/path"}`))
			if fail {
				if err == nil || !strings.Contains(err.Error(), "synthetic refusal") || strings.Join(methods, ",") != "POST,PATCH,DELETE" {
					t.Fatalf("rollback %v %v", methods, err)
				}
				return
			}
			raw, _ := orderedjson.Marshal(value)
			if err != nil || string(raw) != `{"ok":true,"title":null}` || strings.Join(methods, ",") != "POST,PATCH" {
				t.Fatalf("navigation %s %v %v", raw, methods, err)
			}
		})
	}
}
func TestToolsBrowserSourceBindingsAndProjection(t *testing.T) {
	for _, tc := range []struct{ name, args, method, path, body, response, want string }{
		{"browser_page", `{"url":"https://e/x?a=b"}`, "GET", "/workspaces/ws/browser/page?url=https%3A%2F%2Fe%2Fx%3Fa%3Db&include_html=0", "", `{"url":"x","html":"large","markdown":"text","title":"T","engine":"plain","degraded":false}`, `{"markdown":"text","title":"T","engine":"plain","degraded":false}`},
		{"browser_query", `{"url":"https://e","selector":"a > b"}`, "GET", "/workspaces/ws/browser/query?url=https%3A%2F%2Fe&selector=a%20%3E%20b", "", `["match"]`, `["match"]`},
		{"browser_summarize", `{"url":"https://e"}`, "POST", "/workspaces/ws/browser/summarize", `{"url":"https://e"}`, `{"summary":"text"}`, `{"summary":"text"}`},
		{"browser_login", `{"domain":"example.test"}`, "POST", "/workspaces/ws/browser/login", `{"domain":"example.test"}`, `{"logged_in":true}`, `{"logged_in":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if r.Method != tc.method || r.URL.RequestURI() != "/api/v1"+tc.path || string(raw) != tc.body {
					t.Errorf("source binding %s %s %s", r.Method, r.URL, raw)
				}
				io.WriteString(w, tc.response)
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			v, _, err := toolsRunBrowser(context.Background(), h, tc.name, toolsValue(t, tc.args))
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := orderedjson.Marshal(v)
			if string(raw) != tc.want {
				t.Fatal(string(raw))
			}
		})
	}
}
func TestToolsBrowserMarksUnicodeCapAndValidation(t *testing.T) {
	excerpt := strings.Repeat("界", 1001)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/api/v1/workspaces/ws/browser/annotations?url=https%3A%2F%2Fe" {
			t.Error(r.URL.RequestURI())
		}
		raw, _ := orderedjson.Marshal([]any{serverObject(orderedjson.Entry{Key: "excerpt", Value: excerpt}, orderedjson.Entry{Key: "html", Value: "omitted"})})
		w.Write(raw)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	v, rows, err := toolsRunBrowser(context.Background(), h, "browser_marks", toolsValue(t, `{"url":"  https://e  "}`))
	if err != nil || rows == nil || *rows != 1 {
		t.Fatal(err)
	}
	marks, _ := serverValue(v, "marks").([]any)
	if len(marks) != 1 || len([]rune(serverString(marks[0], "excerpt"))) != 1000 {
		t.Fatal("excerpt rune cap differs")
	}
	if _, ok := serverField(marks[0], "html"); ok {
		t.Fatal("raw markup leaked")
	}
	h.creds.workspaceID = nil
	_, _, err = toolsRunBrowser(context.Background(), h, "browser_login", toolsValue(t, `{}`))
	if err == nil || err.Error() != "no workspace context (OTTO_WORKSPACE_ID unset); cannot sign in" {
		t.Fatal(err)
	}
}
func TestToolsBrowserSummarizeBudget(t *testing.T) {
	h := &toolsHTTP{base: "http://127.0.0.1:1", creds: toolsCredentials{workspaceID: ptrString("ws")}, client: &http.Client{Transport: browserDeadlineTransport{t}}}
	_, _, err := toolsRunBrowser(context.Background(), h, "browser_summarize", toolsValue(t, `{"url":"https://e"}`))
	if err != nil {
		t.Fatal(err)
	}
}

type browserDeadlineTransport struct{ t *testing.T }

func (tr browserDeadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	deadline, ok := r.Context().Deadline()
	if !ok || time.Until(deadline) < 899*time.Second || time.Until(deadline) > 900*time.Second {
		tr.t.Fatal("source summarize 15-minute budget changed")
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
}
