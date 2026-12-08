package netguard

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSourcePlainRedirectActualPortsKeepSensitiveHeadersStrippedOnReturn(t *testing.T) {
	sensitive := []string{"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Www-Authenticate"}
	var firstURL, secondURL string
	var mu sync.Mutex
	seen := []http.Header{}
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		http.Redirect(w, r, firstURL+"/return", 302)
	}))
	defer second.Close()
	secondURL = second.URL
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			for _, key := range sensitive {
				if r.Header.Get(key) != "synthetic" {
					t.Errorf("initial %s missing", key)
				}
			}
			http.Redirect(w, r, secondURL+"/next", 302)
			return
		}
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		io.WriteString(w, "fixture")
	}))
	defer first.Close()
	firstURL = first.URL
	client := first.Client()
	client.CheckRedirect = SourceRedirectPolicy
	request, err := http.NewRequest(http.MethodGet, first.URL+"/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range sensitive {
		request.Header.Set(key, "synthetic")
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatal("source loopback redirect/return was not delivered")
	}
	for hop, headers := range seen {
		for _, key := range sensitive {
			if headers.Get(key) != "" {
				t.Errorf("source sensitive header %s leaked at hop%d", key, hop)
			}
		}
	}
}
func TestSourcePlainRedirectActualTenRedirectsAndGuardStillBlocksLiteral(t *testing.T) {
	var count atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count.Add(1); http.Redirect(w, r, "/again", 302) }))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = SourceRedirectPolicy
	response, err := client.Get(server.URL)
	if response != nil {
		response.Body.Close()
	}
	if err == nil || count.Load() != 11 {
		t.Fatalf("source redirect limit requests=%d error=%v", count.Load(), err)
	}
	request, _ := http.NewRequest(http.MethodGet, server.URL, nil)
	if err := GuardedRedirectPolicy(request, nil); err != http.ErrUseLastResponse {
		t.Fatal("guarded literal check weakened")
	}
	if err := SourceRedirectPolicy(request, nil); err != nil {
		t.Fatal("source plain policy denied intentional local target")
	}
}

func TestSourcePlainRedirectUnsupportedSchemeIsErrorWhileGuardedStops(t *testing.T) {
	request, _ := http.NewRequest(http.MethodGet, "ftp://example.test/synthetic", nil)
	if err := SourceRedirectPolicy(request, nil); err == nil {
		t.Fatal("source policy must reject unsupported scheme before custom transport")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "ftp://example.test/synthetic")
		w.WriteHeader(302)
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = SourceRedirectPolicy
	response, err := client.Get(server.URL)
	if response != nil {
		response.Body.Close()
	}
	if err == nil {
		t.Fatal("source plain reqwest rejects unsupported redirect scheme rather than returning302")
	}
}

func TestSourcePlainRedirectInvalidWHATWGPortReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://example.test:65536/synthetic")
		w.WriteHeader(302)
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = SourceRedirectPolicy
	response, err := client.Get(server.URL)
	if response != nil {
		response.Body.Close()
	}
	if err == nil {
		t.Fatal("source plain malformed redirect returned302 instead of builder error")
	}
}

func TestSourcePlainTenRedirectsCanReachFinalResponse(t *testing.T) {
	var count atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		if n < 10 {
			http.Redirect(w, r, fmt.Sprintf("/%d", n+1), 302)
			return
		}
		io.WriteString(w, "done")
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = SourceRedirectPolicy
	response, err := client.Get(server.URL + "/0")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "done" || count.Load() != 11 {
		t.Fatalf("plain source tenredirect chain: count%d error%v", count.Load(), err)
	}
}
