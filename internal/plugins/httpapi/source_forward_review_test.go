package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"otto/internal/identity"
	"otto/internal/plugins/protocol"
	"otto/internal/plugins/supervisor"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type sourceRelayChild struct {
	done chan struct{}
	once sync.Once
}

func (c *sourceRelayChild) Wait() error { <-c.done; return nil }
func (c *sourceRelayChild) Kill() error { c.once.Do(func() { close(c.done) }); return nil }

type sourceRelayLauncher struct{}

func (sourceRelayLauncher) Start(context.Context, supervisor.Command) (supervisor.Child, error) {
	return &sourceRelayChild{done: make(chan struct{})}, nil
}
func sourceForwardFixture(t *testing.T, upstream *httptest.Server, client *http.Client) *Handler {
	t.Helper()
	f := newFixture(t)
	u, e := url.Parse(upstream.URL)
	if e != nil {
		t.Fatal(e)
	}
	port, e := strconv.Atoi(u.Port())
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	m, e := supervisor.New(supervisor.Config{PluginsHome: filepath.Join(dir, "sources"), DataDir: dir, HostAPI: "http://127.0.0.1:1"}, f.manager.Registry(), supervisor.Dependencies{Launcher: sourceRelayLauncher{}, AllocatePort: func() (int, error) { return port, nil }, Probe: func(context.Context, string) error { return nil }, Stdout: io.Discard, Stderr: io.Discard})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(m.Close)
	if _, e = m.Registry().Upsert(context.Background(), protocol.Record{Slug: "fixture", Name: "Fixture", Source: dir, Exec: []string{"never-launched"}, Token: "fixture-token"}); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Enable(context.Background(), "fixture"); e != nil {
		t.Fatal(e)
	}
	return &Handler{o: Options{Manager: m}, client: client}
}
func TestSourcePluginForwardLiveAndDeadlinePredicates(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hung" {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(201)
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	h := sourceForwardFixture(t, upstream, &http.Client{Timeout: 40 * time.Millisecond})
	response := httptest.NewRecorder()
	h.proxy(response, httptest.NewRequest("GET", "/", nil), "fixture", "x", identity.User{})
	if response.Code != 201 {
		t.Fatal(response.Code)
	}
	if response.Body.String() != "ok" {
		t.Fatal(response.Body.String())
	}
	started := time.Now()
	response = httptest.NewRecorder()
	h.proxy(response, httptest.NewRequest("GET", "/", nil), "fixture", "hung", identity.User{})
	if response.Code != 504 {
		t.Fatal(response.Code)
	}
	if time.Since(started) >= 5*time.Second {
		t.Fatal("plugin deadline unbounded")
	}
}
func TestSourcePluginForwardFixedAndChunkedBoundaries(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		for _, size := range []int{protocol.ResponseBodyLimit, protocol.ResponseBodyLimit + 1} {
			t.Run(fmt.Sprintf("chunked=%v/size=%d", chunked, size), func(t *testing.T) {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var header bytes.Buffer
					if e := r.Write(&header); e != nil {
						t.Error(e)
					}
					if header.Len() > 8192 {
						t.Error("fixture request header too large")
					}
					w.Header().Set("Content-Type", "application/json")
					if !chunked {
						w.Header().Set("Content-Length", strconv.Itoa(size))
					}
					w.WriteHeader(201)
					if chunked {
						w.(http.Flusher).Flush()
					}
					_, _ = io.Copy(w, strings.NewReader(strings.Repeat("x", size)))
				}))
				defer upstream.Close()
				h := sourceForwardFixture(t, upstream, proxyClient())
				defer h.client.CloseIdleConnections()
				response := httptest.NewRecorder()
				h.proxy(response, httptest.NewRequest("GET", "/", nil), "fixture", "data", identity.User{})
				status := 201
				if size > protocol.ResponseBodyLimit {
					status = 502
				}
				if response.Code != status {
					t.Fatalf("status=%d want=%d", response.Code, status)
				}
				if size == protocol.ResponseBodyLimit {
					if response.Header().Get("Content-Type") != "application/json" {
						t.Fatal(response.Header())
					}
					if response.Body.Len() != protocol.ResponseBodyLimit {
						t.Fatal(response.Body.Len())
					}
				}
			})
		}
	}
}
