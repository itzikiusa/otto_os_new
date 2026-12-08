package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strconv"
	"strings"
	"testing"
)

func TestSourceConfluenceConstructors(t *testing.T) {
	for _, base := range []string{"https://site.atlassian.net/wiki", "https://site.atlassian.net/", "https://site.atlassian.net"} {
		c := NewConfluenceClient(base, "e", "t")
		if c.t.base != "https://site.atlassian.net" {
			t.Fatal(c.t.base)
		}
	}
	if got := NewConfluenceClient("https://site.atlassian.net", "e", "t").api("/content/123"); got != "https://site.atlassian.net/wiki/rest/api/content/123" {
		t.Fatal(got)
	}
}
func TestSourceConfluenceNextLinkNeverLeavesSite(t *testing.T) {
	c := NewConfluenceClient("http://127.0.0.1:9", "e", "t")
	b := func(s string) any { return map[string]any{"_links": map[string]any{"next": s}} }
	if got := c.nextLink(b("/rest/api/space?start=2")); got != "http://127.0.0.1:9/wiki/rest/api/space?start=2" {
		t.Fatal(got)
	}
	for _, s := range []string{"https://evil.example/rest/api/space", "http://127.0.0.1:99/x"} {
		if got := c.nextLink(b(s)); got != "" {
			t.Fatal(got)
		}
	}
	if got := c.nextLink(map[string]any{"_links": map[string]any{}}); got != "" {
		t.Fatal(got)
	}
}
func TestSourceConfluenceCommentWalkShortPages(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wiki/rest/api/content/P1/child/comment" {
			t.Error(r.URL.Path)
		}
		start, _ := strconv.Atoi(r.URL.Query().Get("start"))
		end := min(start+25, 53)
		results := []any{}
		for i := start; i < end; i++ {
			results = append(results, map[string]any{"id": fmt.Sprintf("c%d", i), "body": map[string]any{"storage": map[string]any{"value": fmt.Sprintf("<p>n%d</p>", i)}}, "history": map[string]any{"createdBy": map[string]any{"displayName": "A"}, "createdDate": "2026-01-01T00:00:00Z"}})
		}
		links := map[string]any{"base": "ignored"}
		if end < 53 {
			prefix := "/rest/api"
			if start == 25 {
				prefix = "/wiki/rest/api"
			}
			links["next"] = fmt.Sprintf("%s/content/P1/child/comment?start=%d&limit=25", prefix, end)
		}
		json.NewEncoder(w).Encode(map[string]any{"results": results, "size": len(results), "_links": links})
	}))
	defer s.Close()
	got, e := NewConfluenceClient(s.URL+"/wiki", "e", "t").ListComments(context.Background(), "P1")
	if e != nil || len(got) != 53 {
		t.Fatal(len(got), e)
	}
}
func TestSourceConfluenceSpacesFollowNextAndCap(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("start") == "2" {
			json.NewEncoder(w).Encode(map[string]any{"results": []any{map[string]any{"key": "C", "name": "c"}}, "_links": map[string]any{}})
		} else {
			json.NewEncoder(w).Encode(map[string]any{"results": []any{map[string]any{"key": "A", "name": "a"}, map[string]any{"key": "B", "name": "b"}}, "_links": map[string]any{"next": "/rest/api/space?start=2&limit=2&status=current"}})
		}
	}))
	defer s.Close()
	c := NewConfluenceClient(s.URL, "e", "t")
	spaces, e := c.ListSpaces(context.Background())
	if e != nil || len(spaces) != 3 || spaces[0].Key != "A" || spaces[1].Key != "B" || spaces[2].Key != "C" {
		t.Fatal(spaces, e)
	}
	_, truncated, e := c.ListSpacesPaged(context.Background())
	if e != nil || truncated {
		t.Fatal(truncated, e)
	}
	capServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"results": []any{map[string]any{"key": "A", "name": "a"}}, "_links": map[string]any{"next": "/rest/api/space?start=1&limit=1&status=current"}})
	}))
	defer capServer.Close()
	spaces, truncated, e = NewConfluenceClient(capServer.URL, "e", "t").ListSpacesPaged(context.Background())
	if e != nil || !truncated || len(spaces) != 20 {
		t.Fatal(spaces, truncated, e)
	}
}
func TestConfluencePrivateWritesAndReadBackFailure(t *testing.T) {
	properties := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Basic ZTp0" {
			t.Error("auth")
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/property"):
			properties++
			w.WriteHeader(503)
		case r.Method == "PUT":
			w.WriteHeader(409)
			fmt.Fprint(w, " newer ")
		case r.Method == "POST":
			var b map[string]any
			if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
				t.Error(e)
			}
			if issueStringAt(b, "body", "storage", "value") != "<p>x</p>" {
				t.Error(b)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "42", "title": "title", "version": map[string]any{"number": 1}, "space": map[string]any{"key": "ENG"}, "body": b["body"], "_links": map[string]any{"webui": "/x"}})
		default:
			w.WriteHeader(503)
			fmt.Fprint(w, "unavailable")
		}
	}))
	defer s.Close()
	c := NewConfluenceClient(s.URL, "e", "t")
	p, e := c.CreatePage(context.Background(), "ENG", "title", "<p>x</p>", nil)
	if e != nil || p.ID != "42" || p.URL != s.URL+"/wiki/x" || properties != 2 {
		t.Fatal(p, e, properties)
	}
	_, e = c.UpdatePage(context.Background(), "42", "title", "<p>x</p>", 1)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict || !strings.Contains(ce.Detail, "re-read") {
		t.Fatal(e)
	}
	v := c.VerifyPage(context.Background(), "42", confluenceExpect())
	if v.OK || len(v.Checks) != 1 || v.Checks[0].Name != "read_back" || !strings.Contains(v.Checks[0].Detail, "the page was written but reading it back answered 503") {
		t.Fatal(v)
	}
}
func TestConfluenceReadbackBypassesRetryAndGetParseLabel(t *testing.T) {
	hits := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(503)
		fmt.Fprint(w, "busy")
	}))
	defer s.Close()
	c := NewConfluenceClient(s.URL, "e", "t")
	v := c.VerifyPage(context.Background(), "id", confluenceExpect())
	if v.OK || hits != 1 {
		t.Fatalf("source read_back sends once: hits=%d %+v", hits, v)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "{") }))
	defer bad.Close()
	_, e := NewConfluenceClient(bad.URL, "e", "t").GetPage(context.Background(), "id")
	if e == nil || !strings.HasPrefix(e.Error(), "upstream: confluence get_page parse:") {
		t.Fatal(e)
	}
}
func TestConfluenceReadBackTextUsesSourceLossyUTF8BeforeJSON(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("{\"title\":\"Titl\xff\",\"version\":{\"number\":1},\"body\":{\"storage\":{\"value\":\"<p>x</p>\"}}}"))
	}))
	defer s.Close()
	v := NewConfluenceClient(s.URL, "e", "t").VerifyPage(context.Background(), "1", PageExpect{Title: "Titl�", Version: 1, Storage: "<p>x</p>"})
	if !v.OK {
		t.Fatalf("source resp.text lossiness precedes serde JSON: %+v", v)
	}
}
