package mcphttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Pinned mcp_capabilities.rs search_tests: every original match, skip, boundary,
// cancellation, walk/byte/time budget, confinement and max assertion is retained.
func TestMCPCapabilitiesSourceSearchVectors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for path, body := range map[string]string{"src/a.rs": "fn Alpha() {}\nlet beta = 1;\nALPHA again\n", "src/deep/b.rs": "nothing here\nalpha\r\n", "node_modules/x/c.js": "alpha\n", "bin.dat": "alpha\x00binary"} {
		p := filepath.Join(root, path)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	limits := searchLimits{max: 100, maxWalk: 20000, maxBytes: 64 << 20, deadline: time.Now().Add(time.Minute)}
	got := searchTree(context.Background(), root, root, "alpha", limits)
	sort.Slice(got.matches, func(i, j int) bool {
		a, b := got.matches[i], got.matches[j]
		if a.File == b.File {
			return a.Line < b.Line
		}
		return a.File < b.File
	})
	want := []codeMatch{{"src/a.rs", 1, "fn Alpha() {}"}, {"src/a.rs", 3, "ALPHA again"}, {"src/deep/b.rs", 2, "alpha"}}
	a, _ := json.Marshal(got.matches)
	b, _ := json.Marshal(want)
	if string(a) != string(b) || got.stopped != nil {
		t.Fatalf("matches=%s stopped=%v", a, got.stopped)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name, why string
		ctx       context.Context
		limits    searchLimits
	}{{"cancel", "cancelled", cancelled, limits}, {"bytes", "byte_budget", context.Background(), limits}, {"time", "time_budget", context.Background(), limits}, {"walk", "walk_limit", context.Background(), limits}}
	cases[1].limits.maxBytes = 1
	cases[2].limits.deadline = time.Now()
	cases[3].limits.maxWalk = 1
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := searchTree(c.ctx, root, root, "alpha", c.limits)
			if o.stopped == nil || *o.stopped != c.why {
				t.Fatalf("stop=%v", o.stopped)
			}
			if c.name == "cancel" && len(o.matches) != 0 {
				t.Fatal(o.matches)
			}
		})
	}
	limits.max = 1
	o := searchTree(context.Background(), root, root, "alpha", limits)
	if len(o.matches) != 1 || o.stopped != nil {
		t.Fatal(o)
	}
	for _, p := range []string{"../etc", "/etc", "nope"} {
		if _, _, e := confineSearch(root, &p); e == nil {
			t.Fatalf("accepted %s", p)
		}
	}
	p := "src"
	r, s, e := confineSearch(root, &p)
	if e != nil || r != root || s != filepath.Join(root, "src") {
		t.Fatal(r, s, e)
	}
}
func TestMCPCapabilitiesSourceHTTP(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "a.txt"), []byte("Alpha\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.Exec("UPDATE workspaces SET root_path=? WHERE id='ws'", root); e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		user, method, path, body string
		status                   int
	}{{"root", "GET", "code-search?q=Alpha", "", 200}, {"viewer", "GET", "code-search?q=Alpha", "", 200}, {"outsider", "GET", "code-search?q=Alpha", "", 403}, {"root", "GET", "code-search?q=", "", 400}, {"root", "GET", "code-search", "", 400}, {"root", "GET", "code-search?q=a&max=-1", "", 400}, {"root", "GET", "code-search?q=a&max=0", "", 200}, {"root", "GET", "code-search?q=a&path=../bad", "", 400}, {"root", "POST", "context-packet", `{"query":" Alpha ","story_id":"echo-only"}`, 200}, {"viewer", "POST", "context-packet", `{}`, 403}, {"root", "POST", "context-packet", `{"max_excerpts":-1}`, 422}, {"root", "GET", "proof-pack?branch=--invalid", "", 200}} {
		r := f.request(t, c.user, c.method, "/api/v1/workspaces/ws/mcp/"+c.path, c.body)
		if r.Code != c.status {
			t.Fatalf("%+v -> %d %s", c, r.Code, r.Body)
		}
	}
}

func TestMCPCapabilitiesProofUsesActualRepoFixedJoinedReads(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	gitStore := gitservice.NewStore(f.store)
	repo, e := gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: "ws", Name: "source repo", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	f.handler.options.CapabilityGit = fixtureStoreCapabilityGit{store: gitStore}
	calls := make(chan []string, 3)
	release := make(chan struct{})
	f.handler.capabilityGit = func(ctx context.Context, path string, args []string) (string, error) {
		if path != repo.Path {
			t.Errorf("path %s", path)
		}
		calls <- append([]string(nil), args...)
		select {
		case <-release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		if args[0] == "diff" {
			return "", errors.New("source failure")
		}
		return strings.Repeat("界", 8001), nil
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result <- f.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/proof-pack?repo_id="+repo.ID+"&branch=feature/source", "")
	}()
	got := [][]string{}
	for i := 0; i < 3; i++ {
		select {
		case args := <-calls:
			got = append(got, args)
		case <-time.After(5 * time.Second):
			t.Fatal("reads were not concurrent")
		}
	}
	select {
	case <-result:
		t.Fatal("returned before reads joined")
	default:
	}
	close(release)
	r := <-result
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	sort.Slice(got, func(i, j int) bool { return got[i][0] < got[j][0] })
	want := [][]string{{"diff", "--stat", "HEAD"}, {"log", "-n", "20", "--pretty=format:%h %an %ad %s", "--date=short", "feature/source"}, {"status", "--porcelain"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	var body struct {
		Repo struct {
			ID, Name, Branch string
			Commits          *string `json:"recent_commits"`
			Status           *string `json:"working_tree_status"`
			Diff             *string `json:"uncommitted_diffstat"`
		}
	}
	if e = json.Unmarshal(r.Body.Bytes(), &body); e != nil {
		t.Fatal(e)
	}
	if body.Repo.ID != repo.ID || body.Repo.Branch != "feature/source" || body.Repo.Commits == nil || utf8.RuneCountInString(*body.Repo.Commits) != 8000 || body.Repo.Status == nil || body.Repo.Diff != nil {
		t.Fatal(body)
	}
	for _, branch := range []string{"--bad", "x..y", "bad:name", "", "unicode界"} {
		if validCapabilityRef(branch) {
			t.Fatal(branch)
		}
		r := f.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/proof-pack?repo_id="+repo.ID+"&branch="+url.QueryEscape(branch), "")
		if r.Code != 400 {
			t.Fatal(branch, r.Code, r.Body)
		}
	}
	if _, e = f.store.Writer.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('other','other','/private','2026-01-01T00:00:00Z')"); e != nil {
		t.Fatal(e)
	}
	r = f.request(t, "root", "GET", "/api/v1/workspaces/other/mcp/proof-pack?repo_id="+repo.ID, "")
	if r.Code != 404 {
		t.Fatal(r.Code, r.Body)
	}
	select {
	case args := <-calls:
		t.Fatal("cross workspace read", args)
	default:
	}
}
func TestMCPCapabilitiesSearchUnicodeAndSourceLines(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "unicode"), []byte("ΟΣ\n"+strings.Repeat("界", 245)+"\r"), 0600); e != nil {
		t.Fatal(e)
	}
	o := searchTree(context.Background(), root, root, "ος", searchLimits{100, 20000, 64 << 20, time.Now().Add(time.Minute)})
	if len(o.matches) != 1 || o.matches[0].Text != "ΟΣ" {
		t.Fatal(o)
	}
	if !reflect.DeepEqual(sourceLines("a\r\nb\r"), []string{"a", "b\r"}) {
		t.Fatal(sourceLines("a\r\nb\r"))
	}
}

func TestMCPCapabilitiesSourceResponseEnvelopes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "a"), []byte("Alpha\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.Exec("UPDATE workspaces SET root_path=? WHERE id='ws'", root); e != nil {
		t.Fatal(e)
	}
	r := f.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/code-search?q=Alpha&max=0", "")
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	var got map[string]any
	if e := json.Unmarshal(r.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if got["truncated"] != true || got["stopped"] != nil || got["query"] != "Alpha" || got["root"] != root || len(got["matches"].([]any)) != 0 {
		t.Fatal(got)
	}
	r = f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp/context-packet", `{"query":" Alpha ","story_id":"echo","max_excerpts":1}`)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	if e := json.Unmarshal(r.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if got["query"] != " Alpha " || got["story_id"] != "echo" || got["assembled_by"] != "otto.get_context_packet" || len(got["code_excerpts"].([]any)) != 1 || got["workspace"].(map[string]any)["root_path"] != root {
		t.Fatal(got)
	}
	for _, tc := range []struct{ q, want string }{{"", "cannot parse integer from empty string"}, {"18446744073709551616", "number too large to fit in target type"}, {"bad", "invalid digit found in string"}} {
		r = f.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/code-search?q=a&max="+tc.q, "")
		if r.Code != 400 || !strings.Contains(r.Body.String(), tc.want) {
			t.Fatal(tc, r.Code, r.Body)
		}
	}
	r = f.request(t, "viewer", "HEAD", "/api/v1/workspaces/ws/mcp/code-search?q=a", "")
	if r.Code != 403 || r.Body.Len() != 0 {
		t.Fatal(r.Code, r.Body)
	}
}

type fixtureStoreCapabilityGit struct {
	store *gitservice.Store
}

func (g fixtureStoreCapabilityGit) GetRepo(ctx context.Context, id string) (CapabilityRepo, error) {
	repo, err := g.store.GetRepo(ctx, id)
	if err != nil {
		return CapabilityRepo{}, err
	}
	return CapabilityRepo{ID: repo.ID, WorkspaceID: repo.WorkspaceID, Name: repo.Name, Path: repo.Path}, nil
}

func (g fixtureStoreCapabilityGit) ReadCapabilityGit(ctx context.Context, path string, args []string) (string, error) {
	local := gitservice.New(path, gitservice.Options{Lifecycle: ctx})
	defer local.Close()
	return local.ReadMCPCapability(ctx, args)
}
