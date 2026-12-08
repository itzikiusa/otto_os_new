package apiclient

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var localRedirectSensitive = []string{"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Www-Authenticate"}

func redirectHeaders() []any {
	headers := []any{map[string]any{"key": "X-Retained", "value": "retained"}}
	for _, name := range localRedirectSensitive {
		headers = append(headers, map[string]any{"key": name, "value": "synthetic"})
	}
	return headers
}
func checkRedirectHeaders(t *testing.T, r *http.Request, sensitive bool) {
	t.Helper()
	for _, name := range localRedirectSensitive {
		want := ""
		if sensitive {
			want = "synthetic"
		}
		if r.Header.Get(name) != want {
			t.Errorf("sensitive=%v %s leaked/lost on %s: %q", sensitive, name, r.URL.Path, r.Header.Get(name))
		}
	}
	if r.Header.Get("X-Retained") != "retained" {
		t.Error("ordinary redirect header was lost")
	}
}
func TestLocalExecutorDefaultTenRedirectsAndEleventhRefusal(t *testing.T) {
	for _, final := range []int{10, 11} {
		t.Run(strconv.Itoa(final), func(t *testing.T) {
			repo := testRepo(t)
			allowLocal(t, repo, "w1")
			executor := newTestExecutor(t, repo, &memorySecrets{values: map[string]string{}})
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
				if n < final {
					http.Redirect(w, r, fmt.Sprintf("/%d", n+1), 302)
					return
				}
				_, _ = io.WriteString(w, "done")
			}))
			defer server.Close()
			response, err := executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/0"})
			if requests.Load() != 11 {
				t.Errorf("source ten-redirect policy delivered %d requests, want11", requests.Load())
			}
			if final == 10 {
				if err != nil || response.Status != 200 || response.Body != "done" {
					t.Fatal("tenth redirect failed to reach final response", response, err)
				}
			} else if err == nil {
				t.Fatal("eleventh redirect was followed", response)
			}
		})
	}
}
func TestLocalExecutorSameOriginRetainsFiveSensitiveHeaders(t *testing.T) {
	repo := testRepo(t)
	allowLocal(t, repo, "w1")
	executor := newTestExecutor(t, repo, &memorySecrets{values: map[string]string{}})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkRedirectHeaders(t, r, true)
		if requests.Add(1) < 3 {
			http.Redirect(w, r, "/next", 302)
			return
		}
		_, _ = io.WriteString(w, "done")
	}))
	defer server.Close()
	response, err := executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL, Headers: redirectHeaders()})
	if err != nil || response.Body != "done" || requests.Load() != 3 {
		t.Fatal(response, err, requests.Load())
	}
}
func TestLocalExecutorCrossPortReturnNeverRestoresSensitiveHeaders(t *testing.T) {
	repo := testRepo(t)
	allowLocal(t, repo, "w1")
	executor := newTestExecutor(t, repo, &memorySecrets{values: map[string]string{}})
	var firstURL string
	var requests atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		checkRedirectHeaders(t, r, false)
		http.Redirect(w, r, firstURL+"/return", 302)
	}))
	defer second.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/start" {
			checkRedirectHeaders(t, r, true)
			http.Redirect(w, r, second.URL+"/cross", 302)
			return
		}
		checkRedirectHeaders(t, r, false)
		_, _ = io.WriteString(w, "done")
	}))
	defer first.Close()
	firstURL = first.URL
	response, err := executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: first.URL + "/start", Headers: redirectHeaders()})
	if err != nil || response.Body != "done" || requests.Load() != 3 {
		t.Fatal(response, err, requests.Load())
	}
}

type redirectBufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *redirectBufferedConn) Read(raw []byte) (int, error) { return c.reader.Read(raw) }

type redirectDualListener struct {
	net.Listener
	tls *tls.Config
}

func (l *redirectDualListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	reader := bufio.NewReader(conn)
	first, err := reader.Peek(1)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	buffered := &redirectBufferedConn{Conn: conn, reader: reader}
	if first[0] == 22 {
		return tls.Server(buffered, l.tls), nil
	}
	return buffered, nil
}
func TestLocalExecutorSamePortSchemeChangeAndReturnStayStripped(t *testing.T) {
	repo := testRepo(t)
	allowLocal(t, repo, "w1")
	executor := newTestExecutor(t, repo, &memorySecrets{values: map[string]string{}})
	seed := httptest.NewTLSServer(http.NotFoundHandler())
	config := seed.TLS.Clone()
	config.NextProtos = []string{"http/1.1"}
	seed.Close()
	server := httptest.NewUnstartedServer(nil)
	server.Listener = &redirectDualListener{Listener: server.Listener, tls: config}
	authority := server.Listener.Addr().String()
	var requests atomic.Int32
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/start":
			if r.TLS == nil {
				t.Error("initial request did not use real TLS")
			}
			checkRedirectHeaders(t, r, true)
			http.Redirect(w, r, "http://"+authority+"/plain", 302)
		case "/plain":
			if r.TLS != nil {
				t.Error("scheme change was not real plaintext")
			}
			checkRedirectHeaders(t, r, false)
			http.Redirect(w, r, "https://"+authority+"/return", 302)
		case "/return":
			if r.TLS == nil {
				t.Error("return did not restore TLS")
			}
			checkRedirectHeaders(t, r, false)
			_, _ = io.WriteString(w, "done")
		default:
			t.Error("unexpected path", r.URL.Path)
			w.WriteHeader(500)
		}
	})
	server.Start()
	defer server.Close()
	verify := false
	response, err := executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: "https://" + authority + "/start", Headers: redirectHeaders(), VerifySSL: &verify})
	if err != nil || response.Body != "done" || requests.Load() != 3 {
		t.Fatal(response, err, requests.Load())
	}
}
