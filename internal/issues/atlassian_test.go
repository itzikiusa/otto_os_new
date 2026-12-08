package issues

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceAtlassianCleartextAndCache(t *testing.T) {
	tr := newAtlassianTransport("jira", "http://example.com", "e", "t")
	if e := tr.ensureTLS(); e == nil || !strings.Contains(e.Error(), "jira base url") {
		t.Fatal(e)
	}
	for _, base := range []string{"https://x.atlassian.net", "http://127.0.0.1:9"} {
		if e := newAtlassianTransport("jira", base, "e", "t").ensureTLS(); e != nil {
			t.Fatal(e)
		}
	}
	for i := 0; i < 42; i++ {
		cachedIssueClient(string(rune(i)))
	}
	issueClients.Lock()
	defer issueClients.Unlock()
	if len(issueClients.entries) > 32 {
		t.Fatal(len(issueClients.entries))
	}
}
func TestSourceAtlassianRateLimits(t *testing.T) {
	for _, c := range []struct {
		status  int
		header  string
		seconds uint64
		present bool
	}{{429, "7", 7, true}, {429, "", 1, true}, {503, "3", 3, true}, {503, "", 0, false}, {500, "3", 0, false}} {
		h := http.Header{}
		if c.header != "" {
			h.Set("Retry-After", c.header)
		}
		v, ok := rateLimitWait(c.status, h, time.Now())
		if ok != c.present || v != c.seconds {
			t.Fatalf("%+v %d %v", c, v, ok)
		}
	}
}
func TestSourceAtlassianStatuses(t *testing.T) {
	h := http.Header{"Retry-After": []string{"42"}}
	e := statusError("jira", "jira search", 429, h, "")
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.Upstream || typed.Detail != "jira rate limited — retry in 42s" {
		t.Fatal(e)
	}
	for _, status := range []int{401, 403} {
		e := statusError("jira", "jira search", status, nil, strings.Repeat("x", 1500))
		if !errors.As(e, &typed) || typed.Kind != core.Forbidden || !strings.Contains(typed.Detail, "update the token") || len(typed.Detail) >= 1000 {
			t.Fatal(e)
		}
	}
	e = statusError("confluence", "confluence get_page", 502, nil, "down")
	if !strings.Contains(e.Error(), "confluence get_page failed (502") {
		t.Fatal(e)
	}
	long := strings.Repeat("x", 550)
	e = upstreamStatus("jira get", 502, long)
	if !strings.Contains(e.Error(), "jira get failed (502 Bad Gateway)") || !strings.HasSuffix(e.Error(), "…") || len(e.Error()) >= len(long) {
		t.Fatal(e)
	}
}
func TestSourceAtlassianReadRetryWriteNot(t *testing.T) {
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Basic ZTp0" {
			t.Error("bad basic auth")
		}
		n := hits.Add(1)
		if n%2 == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		io.WriteString(w, "ok")
	}))
	defer s.Close()
	tr := newAtlassianTransport("jira", s.URL, "e", "t")
	resp, e := tr.send(context.Background(), "GET", s.URL+"/x", nil, nil, "jira read")
	if e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "ok" || hits.Load() != 2 {
		t.Fatal(string(b), hits.Load())
	}
	_, e = tr.send(context.Background(), "POST", s.URL+"/x", nil, nil, "jira write")
	if e == nil || !strings.Contains(e.Error(), "jira rate limited — retry in 1s") || hits.Load() != 3 {
		t.Fatal(e, hits.Load())
	}
}
func TestAtlassianRetryCancellationAndHugeSeconds(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Retry-After", "10"); w.WriteHeader(429) }))
	defer s.Close()
	tr := newAtlassianTransport("jira", s.URL, "e", "t")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e := tr.send(ctx, "GET", s.URL, nil, nil, "jira read")
	if e == nil {
		t.Fatal("cancellation accepted")
	}
	h := http.Header{"Retry-After": []string{"18446744073709551615"}}
	if v, ok := rateLimitWait(429, h, time.Now()); !ok || v != ^uint64(0) {
		t.Fatal(v, ok)
	}
}
func TestAtlassianErrorBodyUsesRustLossyBoundaries(t *testing.T) {
	for _, c := range []struct {
		raw  []byte
		want string
	}{{[]byte{0xff, 0xff}, "��"}, {[]byte{0xe1, 0x80}, "�"}} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=iso-8859-1")
			w.WriteHeader(502)
			w.Write(c.raw)
		}))
		tr := newAtlassianTransport("jira", s.URL, "e", "t")
		_, e := tr.send(context.Background(), "GET", s.URL, nil, nil, "jira error")
		s.Close()
		if e == nil || !strings.HasSuffix(e.Error(), c.want) {
			t.Fatalf("%x got %v want suffix%q", c.raw, e, c.want)
		}
	}
}
func TestAtlassianRedirectPortBoundaryDropsCredentialEveryHop(t *testing.T) {
	var leaked atomic.Int32
	var target *httptest.Server
	target = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Add(1)
		}
		if r.URL.Path == "/first" {
			http.Redirect(w, r, target.URL+"/second", 302)
		} else {
			io.WriteString(w, "ok")
		}
	}))
	defer target.Close()
	initial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Basic ZTp0" {
			t.Error("initial credential missing")
		}
		http.Redirect(w, r, target.URL+"/first", 302)
	}))
	defer initial.Close()
	tr := newAtlassianTransport("jira", initial.URL, "e", "t")
	resp, e := tr.send(context.Background(), "GET", initial.URL, nil, nil, "jira attachment")
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if leaked.Load() != 0 {
		t.Fatalf("source reqwest strips sensitive headers across port and later hops: leaked=%d", leaked.Load())
	}
}
func TestAtlassianAllowsSourceTenRedirects(t *testing.T) {
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		if n < 10 {
			http.Redirect(w, r, fmt.Sprintf("%s/%d", s.URL, n+1), 302)
		} else {
			io.WriteString(w, "done")
		}
	}))
	defer s.Close()
	tr := newAtlassianTransport("jira", s.URL, "e", "t")
	resp, e := tr.send(context.Background(), "GET", s.URL+"/0", nil, nil, "jira read")
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if string(raw) != "done" {
		t.Fatal(string(raw))
	}
}
func TestAtlassianHeaderTextMatchesSourceVisibleASCII(t *testing.T) {
	if wait, ok := rateLimitWait(429, http.Header{"Retry-After": []string{"\t7\t"}}, time.Now()); !ok || wait != 7 {
		t.Error(wait, ok)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", string([]byte{0xff}))
		w.Write([]byte{1})
	}))
	defer s.Close()
	mime, _, e := NewJiraClient(s.URL, "e", "t").AttachmentBytes(context.Background(), "id")
	if e != nil || mime != "application/octet-stream" {
		t.Fatalf("source invalid header falls back: %q,%v", mime, e)
	}
}
func TestSourceInitialRequestUsesWHATWGURL(t *testing.T) {
	var paths []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		fmt.Fprint(w, `{"data":{"teams":{"nodes":[]}}}`)
	}))
	defer s.Close()
	tr := newAtlassianTransport("jira", s.URL, "fixture@example.com", "fixture")
	resp, e := tr.directRaw(context.Background(), "GET", s.URL+`/first\next/../last`, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if _, _, e := NewLinearClientWithEndpoint(s.URL+`/first\next/../last`, "lin_api_fixture_url").ListProjectsPaged(context.Background()); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(paths, []string{"/first/last", "/first/last"}) {
		t.Fatal(paths)
	}
}
func TestSourceRetryAfterLeadingPlus(t *testing.T) {
	h := http.Header{"Retry-After": {"+3600"}}
	wait, ok := rateLimitWait(429, h, time.Now())
	if !ok || wait != 3600 {
		t.Fatalf("source u64 parse +3600: got %d %v", wait, ok)
	}
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "+3600")
		w.WriteHeader(429)
		fmt.Fprint(w, "fixture rate limit")
	}))
	defer s.Close()
	_, e := NewJiraClient(s.URL, "fixture@example.com", "fixture").GetIssue(context.Background(), "K-1")
	if e == nil || !strings.Contains(e.Error(), "3600s") || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
}
