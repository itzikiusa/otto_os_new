package mcpstdio

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"otto/internal/orderedjson"
)

func privateToolsHTTP(t *testing.T, server *httptest.Server) *toolsHTTP {
	t.Helper()
	client, closeClient, err := newHTTPClient(context.Background(), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeClient)
	return &toolsHTTP{client: client, base: server.URL + "//", creds: toolsCredentials{token: "synthetic-session", sessionID: ptrString("native-session")}}
}
func TestToolsHTTPActualMethodsSessionAndSourceJSON(t *testing.T) {
	for _, method := range []string{"GET", "POST", "PUT", "PATCH"} {
		t.Run(method, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != method || r.URL.RequestURI() != "/api/v1/synthetic?keep=1" {
					t.Errorf("wire %s %s", r.Method, r.URL.RequestURI())
				}
				if r.Header.Get("Authorization") != "Bearer synthetic-session" || r.Header.Get("X-Otto-Session") != "native-session" {
					t.Error("source headers")
				}
				raw, _ := io.ReadAll(r.Body)
				if method == "GET" {
					if len(raw) != 0 {
						t.Error("GET body")
					}
				} else {
					if string(raw) != `{"z":1.0,"a":18446744073709551615}` {
						t.Errorf("synthetic payload=%s", raw)
					}
				}
				io.WriteString(w, `{"z":1.0,"a":18446744073709551615}`)
			}))
			defer server.Close()
			body, _ := orderedjson.Decode([]byte(`{"z":1.0,"a":18446744073709551615}`))
			value, err := privateToolsHTTP(t, server).json(context.Background(), method, "/synthetic?keep=1", body, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := orderedjson.Marshal(value)
			if string(raw) != `{"z":1.0,"a":18446744073709551615}` {
				t.Errorf("Value=%s", raw)
			}
		})
	}
}
func TestToolsHTTPSourceEmptySuccessErrorMessageAndCaps(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
		chunked    bool
	}{
		{"empty", "", 204, `{"ok":true}`, false},
		{"ascii-space", " \t\r\n", 200, `{"ok":true}`, false},
		{"json-message", `{"message":"candidate directory","error":"lower priority"}`, 404, "daemon returned 404 Not Found: candidate directory", false},
		{"null-message-shadows-error", `{"message":null,"error":"hidden"}`, 403, `daemon returned 403 Forbidden: {"message":null,"error":"hidden"}`, false},
		{"header-cap", strings.Repeat("x", 1024*1024+1), 200, "response too large (1048577 bytes > 1048576 cap)", false},
		{"actual-chunk-cap", strings.Repeat("x", 1024*1024+1), 200, "response too large (1048577 bytes > 1048576 cap)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !tc.chunked {
					w.Header().Set("Content-Length", strconv.Itoa(len(tc.body)))
				}
				w.WriteHeader(tc.status)
				if tc.chunked {
					w.(http.Flusher).Flush()
				}
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			value, err := privateToolsHTTP(t, server).json(context.Background(), "GET", "/synthetic", nil, time.Second)
			if tc.status == 200 && len(tc.body) < 1024*1024 || tc.status == 204 {
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := orderedjson.Marshal(value)
				if string(raw) != tc.want {
					t.Errorf("success=%s", raw)
				}
			} else {
				if err == nil || err.Error() != tc.want {
					t.Fatalf("source error=%v", err)
				}
			}
		})
	}
}
func TestToolsHTTPSourceTextTailAndDeleteSuccessDoesNotParse(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{strings.Repeat("界", toolsMaxTextChars+1), strings.Repeat("界", toolsMaxTextChars)},
		// A late newline is retained: source scans only the first512 bytes of the kept window.
		{strings.Repeat("界", toolsMaxTextChars+1) + "\nnewest", strings.Repeat("界", toolsMaxTextChars-7) + "\nnewest"},
		{"old\n" + strings.Repeat("界", toolsMaxTextChars-1), strings.Repeat("界", toolsMaxTextChars-1)},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.text) }))
		got, truncated, err := privateToolsHTTP(t, server).text(context.Background(), "/synthetic")
		if err != nil {
			t.Fatal(err)
		}
		if !truncated || got != tc.want {
			t.Fatal("source Unicode tail/newline boundary mismatch")
		}
		server.Close()
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" {
			t.Error("delete method")
		}
		io.WriteString(w, "not JSON, source ignores successful DELETE body")
	}))
	defer server.Close()
	if err := privateToolsHTTP(t, server).delete(context.Background(), "/synthetic"); err != nil {
		t.Fatal(err)
	}
}
func TestToolsHTTPSourceParseOKBodyStrictWhitespaceAndUnicode(t *testing.T) {
	for _, raw := range [][]byte{[]byte("\v"), []byte("\u00a0"), {0xff}} {
		if _, err := toolsParseOKBody(raw); err == nil || !strings.HasPrefix(err.Error(), "parse json: ") {
			t.Fatalf("accepted source invalid body %q", raw)
		}
	}
	if got := toolsDaemonError(403, []byte(`{"error":"`+strings.Repeat("界", 4001)+`"}`)); got != "daemon returned 403 Forbidden: "+strings.Repeat("界", 4000) {
		t.Fatal("structured Unicode error cap")
	}
	got := toolsDaemonError(503, bytes.Repeat([]byte("界"), 301))
	if got != "daemon returned 503 Service Unavailable: "+strings.Repeat("界", 300) {
		t.Fatal("raw Unicode error cap")
	}
}

func TestToolsHTTPSourceTailNewlineScanUsesBytes(t *testing.T) {
	for _, n := range []int{511, 512} {
		text := "X" + strings.Repeat("x", n) + "\n" + strings.Repeat("y", 599-n)
		got, truncated := toolsTailText(text, 600)
		want := text[1:]
		if n == 511 {
			want = strings.Repeat("y", 88)
		}
		if !truncated || got != want {
			t.Fatalf("newline byte offset%d changed", n)
		}
	}
}
