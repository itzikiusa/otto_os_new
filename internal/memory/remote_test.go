package memory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func remoteFixtureMemory(id string) Memory {
	m := Memory{ID: id, WorkspaceID: "w", Collection: "product", RecordType: "item", Scope: Workspace, Kind: "fact", Title: "note", Body: "shared body", Entities: []string{}, Tags: []string{}, Refs: []MemoryRef{}, SourceKind: "manual", Confidence: 1, Salience: 1, ContentHash: "hash", Active: true, Version: 1, CreatedBy: "alice", CreatedAt: "now", UpdatedAt: "now", Visibility: "shared", State: "accepted"}
	return m
}
func TestRemoteSourceWireRoutesAuthAndIgnoredFilters(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer member-token" {
			t.Error("wrongmemberidentity")
		}
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/prefix/api/v1/workspaces/w/memories" && r.Method == "POST":
			var input NewMemory
			if e := json.NewDecoder(r.Body).Decode(&input); e != nil {
				t.Error(e)
			}
			_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
		case strings.HasSuffix(r.URL.Path, "/links"):
			_ = json.NewEncoder(w).Encode([]MemoryLink{})
		case strings.HasSuffix(r.URL.Path, "/memory/search"):
			var q map[string]any
			_ = json.NewDecoder(r.Body).Decode(&q)
			if _, ok := q["viewer"]; ok {
				t.Error("viewerleaked")
			}
			_ = json.NewEncoder(w).Encode([]MemoryHit{})
		case strings.HasSuffix(r.URL.Path, "/memory/recall"):
			var q map[string]any
			_ = json.NewDecoder(r.Body).Decode(&q)
			if len(q) != 3 || q["story_id"] != "s" || q["token_budget"] != float64(17) {
				t.Error(q)
			}
			_ = json.NewEncoder(w).Encode(RecallBrief{StoryID: "s", Sections: []BriefSection{}, Used: []string{}})
		case r.Method == "DELETE":
			w.WriteHeader(204)
		case r.URL.Path == "/prefix/api/v1/workspaces/w/memories" && r.Method == "GET":
			_ = json.NewEncoder(w).Encode([]Memory{})
		default:
			_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
		}
	}))
	defer host.Close()
	client := NewRemoteClient(host.URL+"/prefix///", "member-token")
	defer client.Close()
	ctx := context.Background()
	n := DefaultNewMemory()
	n.Scope = Workspace
	n.Kind = "fact"
	n.Title = "n"
	n.Body = "body"
	n.SourceKind = "manual"
	if rows, e := client.Save(ctx, "w", []NewMemory{n, n}); e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	if _, e := client.Get(ctx, "w", "m"); e != nil {
		t.Fatal(e)
	}
	collection, kind, story, tag, viewer := "team space", "fact", "s", "ignoredtag", "ignoredviewer"
	if _, e := client.List(ctx, "w", ListFilter{Collection: &collection, Kind: &kind, StoryID: &story, Tag: &tag, Viewer: &viewer, IncludeInactive: true, Limit: 4}); e != nil {
		t.Fatal(e)
	}
	title := "edited"
	if _, e := client.Update(ctx, "w", "m", MemoryPatch{Title: &title}); e != nil {
		t.Fatal(e)
	}
	if e := client.Forget(ctx, "w", "m"); e != nil {
		t.Fatal(e)
	}
	if _, e := client.Search(ctx, "w", MemoryQuery{Viewer: &viewer, K: 9}); e != nil {
		t.Fatal(e)
	}
	if _, e := client.RecallBrief(ctx, "w", "s", RecallOpts{TokenBudget: 17, Kinds: []string{"ignored"}, Viewer: &viewer}); e != nil {
		t.Fatal(e)
	}
	if _, e := client.Links(ctx, "w", "m"); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"POST /prefix/api/v1/workspaces/w/memories", "POST /prefix/api/v1/workspaces/w/memories", "GET /prefix/api/v1/workspaces/w/memories/m", "GET /prefix/api/v1/workspaces/w/memories?collection=team+space&kind=fact&story_id=s&limit=4", "PATCH /prefix/api/v1/workspaces/w/memories/m", "DELETE /prefix/api/v1/workspaces/w/memories/m", "POST /prefix/api/v1/workspaces/w/memory/search", "POST /prefix/api/v1/workspaces/w/memory/recall", "GET /prefix/api/v1/workspaces/w/memories/m/links"}
	if len(seen) != len(want) {
		t.Fatal(seen)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatal(i, seen[i], want[i])
		}
	}
}
func TestRemoteSourceErrorsAndCloseHaveNoLocalFallback(t *testing.T) {
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte("host denied"))
	}))
	defer host.Close()
	c := NewRemoteClient(host.URL, "")
	_, e := c.Get(context.Background(), "w", "m")
	if e == nil || e.Error() != "upstream: remote memory 403 Forbidden: host denied" {
		t.Fatal(e)
	}
	if e = c.Forget(context.Background(), "w", "m"); e == nil || e.Error() != "upstream: remote memory delete 403 Forbidden" {
		t.Fatal(e)
	}
	c.Close()
	_, e = c.Get(context.Background(), "w", "m")
	if e == nil {
		t.Fatal("closed remote fell back")
	}
}
func TestRemoteTypedResponseRejectsInvalidKnownFieldsButIgnoresUnknown(t *testing.T) {
	base, _ := json.Marshal(remoteFixtureMemory("m"))
	valid := string(base)
	cases := []struct {
		name, body string
		wantErr    bool
	}{
		{"missing", `{"id":"m"}`, true}, {"duplicate", strings.Replace(valid, `"id":"m"`, `"id":"m","id":"again"`, 1), true}, {"scope", strings.Replace(valid, `"scope":"workspace"`, `"scope":"unknown"`, 1), true}, {"nullvec", strings.Replace(valid, `"tags":[]`, `"tags":null`, 1), true}, {"floatinteger", strings.Replace(valid, `"version":1`, `"version":1.0`, 1), true}, {"unknownIgnoredAny", valid[:len(valid)-1] + `,"future":{"x":1e400,"s":"\ud800"}}`, false},
		{"mapScope", strings.Replace(valid, `"scope":"workspace"`, `"scope":{"workspace":null}`, 1), false},
		{"wideF32", strings.Replace(valid, `"confidence":1`, `"confidence":1e39`, 1), false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var m Memory
			e := decodeRemote([]byte(tt.body), &m)
			if (e != nil) != tt.wantErr {
				t.Fatalf("decode error=%v wanted error=%v", e, tt.wantErr)
			}
		})
	}
	var hits []MemoryHit
	if e := decodeRemote([]byte(`[{"memory":`+valid+`,"score":1}]`), &hits); e != nil || len(hits) != 1 || hits[0].Why == nil || hits[0].Reasons == nil {
		t.Fatal(hits, e)
	}
}
func TestRemoteSequentialSaveRetainsEarlierHostCommitAndStops(t *testing.T) {
	n := 0
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 2 {
			w.WriteHeader(409)
			_, _ = w.Write([]byte("second refused"))
			return
		}
		_ = json.NewEncoder(w).Encode(remoteFixtureMemory("first"))
	}))
	defer h.Close()
	c := NewRemoteClient(h.URL, "")
	defer c.Close()
	_, e := c.Save(context.Background(), "w", []NewMemory{DefaultNewMemory(), DefaultNewMemory(), DefaultNewMemory()})
	if e == nil || n != 2 {
		t.Fatal(n, e)
	}
}
func TestRemoteCloseCancelsAndJoinsAcceptedRequest(t *testing.T) {
	started := make(chan struct{})
	finished := make(chan struct{})
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done(); close(finished) }))
	defer h.Close()
	c := NewRemoteClient(h.URL, "")
	done := make(chan error, 1)
	go func() { _, e := c.Get(context.Background(), "w", "m"); done <- e }()
	<-started
	if e := c.Close(); e != nil {
		t.Fatal(e)
	}
	if e := <-done; e == nil {
		t.Fatal("canceled request succeeded")
	}
	<-finished
}

func TestRemoteSourceDecodeErrorDoesNotExposePayloadDetails(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"body":"private malformed response"}`))
	}))
	defer h.Close()
	c := NewRemoteClient(h.URL, "")
	defer c.Close()
	_, e := c.Get(context.Background(), "w", "m")
	if e == nil || e.Error() != "upstream: remote memory decode: error decoding response body" {
		t.Fatal(e)
	}
}

// Source workspace reqwest has no gzip feature; ClientBuilder inserts Accept
// */* and no default User-Agent. Go's transport defaults differ observably.
func TestRemoteSourceDefaultHTTPHeaders(t *testing.T) {
	seen := make(chan http.Header, 1)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		_ = json.NewEncoder(w).Encode(remoteFixtureMemory("m"))
	}))
	defer h.Close()
	c := NewRemoteClient(h.URL, "")
	defer c.Close()
	if _, e := c.Get(context.Background(), "w", "m"); e != nil {
		t.Fatal(e)
	}
	headers := <-seen
	if headers.Get("Accept") != "*/*" || headers.Get("Accept-Encoding") != "" || headers.Get("User-Agent") != "" {
		t.Fatalf("source defaults differ: Accept=%q Encoding=%q UA=%q", headers.Get("Accept"), headers.Get("Accept-Encoding"), headers.Get("User-Agent"))
	}
}
