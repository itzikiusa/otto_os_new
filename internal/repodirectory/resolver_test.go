package repodirectory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func privateEnv(name string) (string, bool) {
	if name == "HOME" {
		return "/private/owned-home", true
	}
	return "", false
}
func entry(id, ws, name, path string, remote *string) Entry {
	return Entry{Repo: Repo{ID: id, WorkspaceID: ws, Name: name, Path: path, RemoteURL: remote}, WorkspaceName: ws + "-name"}
}
func fixture() []Entry {
	return []Entry{
		entry("r-promo", "ws-b", "promotions", "/Users/me/promotions", ptr("https://me@bitbucket.org/team/promotions.git")),
		entry("r-games", "ws-b", "games_management", "/Users/me/games_management", ptr("git@bitbucket.org:team/games_management.git")),
		entry("r-otto", "ws-a", "otto_os", "/Users/me/otto_os", ptr("https://github.com/acme/otto_os.git")),
		entry("r-nested", "ws-a", "mcp", "/Users/me/otto_os/mcp", ptr("https://github.com/acme/mcp.git")),
		entry("r-dup-a", "ws-a", "shared", "/Users/me/a/shared", ptr("https://github.com/acme/shared.git")),
		entry("r-dup-b", "ws-b", "shared", "/Users/me/b/shared", ptr("git@github.com:acme/shared.git")),
	}
}
func one(t *testing.T, m MatchResult, id string, by MatchedBy) {
	t.Helper()
	if m.Entry == nil || m.Entry.Repo.ID != id || m.MatchedBy != by || len(m.Ambiguous) != 0 {
		t.Fatalf("match=%+v want %s/%s", m, id, by)
	}
}
func kind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != k {
		t.Fatalf("want %v got %v", k, e)
	}
}
func TestSourceNormalizePathOnlyCallerHomeNoCanonicalization(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{{"~/repo/", "/private/owned-home/repo", true}, {"~", "/private/owned-home", true}, {"/a/b//", "/a/b", true}, {"~bob/repo", "", false}, {"/a/link/../x", "/a/link/../x", true}, {"", "/", true}} {
		got, ok := NormalizePath(tc.in, privateEnv)
		if got != tc.want || ok != tc.ok {
			t.Fatal(tc, got, ok)
		}
	}
	if m := Match([]Entry{entry("r", "ws", "repo", "/private/owned-homebob/repo", nil)}, "~bob/repo", nil, privateEnv); m.Entry != nil {
		t.Fatal(m)
	}
	lookup := func(name string) (string, bool) {
		if name == "HOME" {
			return string([]byte{255}), true
		}
		if name == "USERPROFILE" {
			return "/fallback", true
		}
		return "", false
	}
	if got, ok := NormalizePath("~/x", lookup); !ok || got != "/fallback/x" {
		t.Fatal(got, ok)
	}
}
func TestSourceNormalizeRemoteSpellings(t *testing.T) {
	for _, raw := range []string{"https://u@bitbucket.org/team/app.git", "https://bitbucket.org/team/app", "git@bitbucket.org:team/app.git", "ssh://git@bitbucket.org:22/team/app.git", "HTTPS://BITBUCKET.ORG/team/app/"} {
		if got := NormalizeRemote(raw); got != "bitbucket.org/team/app" {
			t.Fatal(raw, got)
		}
	}
}
func TestSourceResolveByIDPathRemoteName(t *testing.T) {
	entries := fixture()
	for _, tc := range []struct {
		ref, id string
		by      MatchedBy
	}{{"r-otto", "r-otto", ByID}, {"/Users/me/otto_os/crates/x", "r-otto", ByPath}, {"/Users/me/otto_os/mcp/src/", "r-nested", ByPath}, {"team/games_management", "r-games", ByRemote}, {"https://bitbucket.org/team/games_management", "r-games", ByRemote}, {"bitbucket.org/team/promotions", "r-promo", ByRemote}, {"Games_Management", "r-games", ByName}} {
		one(t, Match(entries, tc.ref, nil, privateEnv), tc.id, tc.by)
	}
}
func TestSourceRemoteLikeNeverPicksDifferentRecordedRemote(t *testing.T) {
	es := fixture()
	if m := Match(es, "other/otto_os", nil, privateEnv); m.Entry != nil || len(m.Ambiguous) != 0 {
		t.Fatal(m)
	}
	es = append(es, entry("r-local", "ws-a", "scratchpad", "/synthetic/scratchpad", nil))
	one(t, Match(es, "acme/scratchpad", nil, privateEnv), "r-local", ByName)
}
func TestSourceAmbiguityAndWorkspacePreference(t *testing.T) {
	es := fixture()
	for _, ref := range []string{"shared", "acme/shared"} {
		m := Match(es, ref, nil, privateEnv)
		if m.Entry != nil || len(m.Ambiguous) != 2 {
			t.Fatal(m)
		}
		e := AmbiguousError(ref, m.Ambiguous)
		kind(t, e, core.Conflict)
		if !strings.Contains(e.Error(), "r-dup-a") || !strings.Contains(e.Error(), "ws-b-name") {
			t.Fatal(e)
		}
	}
	one(t, Match(es, "shared", ptr("ws-b"), privateEnv), "r-dup-b", ByName)
	one(t, Match(es, "acme/shared", ptr("ws-a"), privateEnv), "r-dup-a", ByRemote)
}
func TestSourceNotFoundNearMissAvailableAndCandidateCap(t *testing.T) {
	es := fixture()
	near := NotFoundError("no git repository matches 'games'", "games", es).Error()
	if !strings.Contains(near, "Closest matches") || !strings.Contains(near, "r-games") || strings.Contains(near, "r-otto") {
		t.Fatal(near)
	}
	all := NotFoundError("x", "zz", es).Error()
	if !strings.Contains(all, "Repositories you can use") || !strings.Contains(all, "r-otto") {
		t.Fatal(all)
	}
	none := NotFoundError("x", "zz", nil).Error()
	if !strings.Contains(none, "Add repository") {
		t.Fatal(none)
	}
	many := make([]Entry, 30)
	for i := range many {
		many[i] = entry(fmt.Sprintf("r%02d", i), "ws", "repo", "/p", nil)
	}
	e := NotFoundError("x", "zz", many).Error()
	if strings.Count(e, "\n- ") != 25 || !strings.Contains(e, "… and 5 more — call otto_list_repos") {
		t.Fatal(e)
	}
}
func TestSourceListingSortAndCompactRows(t *testing.T) {
	es := fixture()
	SortForListing(es, ptr("ws-b"))
	if es[0].Repo.Name != "games_management" {
		t.Fatal(es)
	}
	for i := 0; i < 3; i++ {
		if es[i].Repo.WorkspaceID != "ws-b" {
			t.Fatal(es)
		}
	}
	raw, _ := json.Marshal(es[0].Row(ptr("ws-b")))
	var row map[string]any
	_ = json.Unmarshal(raw, &row)
	if len(row) != 8 || row["workspace_name"] != "ws-b-name" || row["current"] != true || row["provider"] != nil {
		t.Fatal(string(raw))
	}
	if got := (Resolved{Entry: es[0]}).Label(); got != "games_management (workspace: ws-b-name)" {
		t.Fatal(got)
	}
	// Rust lowercase sorting is contextual Unicode; ASCII-only name matching is
	// deliberately a different operation from listing/near-miss lowercase.
	es = []Entry{entry("a", "ws", "ΟΣ", "/a", nil), entry("b", "ws", "οσ", "/b", nil)}
	SortForListing(es, nil)
	if es[0].Repo.ID != "a" {
		t.Fatal(es)
	}
	if m := Match(es, "ος", nil, privateEnv); m.Entry != nil {
		t.Fatal("non-ASCII eq_ignore_ascii_case became Unicode case-fold", m)
	}
}

type world struct {
	s                 *state.Store
	r                 *Resolver
	owner, alice, bob identity.User
	wa, wb            workspaces.Workspace
	ra, rb            gitservice.Repo
	session           sessionsrepo.Session
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	w := &world{s: s}
	for _, p := range []struct {
		name string
		u    *identity.User
	}{{"owner", &w.owner}, {"alice", &w.alice}, {"bob", &w.bob}} {
		*p.u, e = identity.New(s).Create(ctx, p.name, "fixture", p.name, false)
		if e != nil {
			t.Fatal(e)
		}
	}
	ws := workspaces.New(s)
	w.wa, e = ws.Create(ctx, "alpha", t.TempDir(), w.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	w.wb, e = ws.Create(ctx, "beta", t.TempDir(), w.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []struct {
		u    identity.User
		role workspaces.Role
	}{{w.alice, workspaces.Viewer}, {w.bob, workspaces.Editor}} {
		if e = ws.SetMember(ctx, w.wa.ID, p.u.ID, p.role); e != nil {
			t.Fatal(e)
		}
	}
	for _, u := range []identity.User{w.owner, w.alice} {
		if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Git, Capability: access.View}}); e != nil {
			t.Fatal(e)
		}
	}
	git := gitservice.NewStore(s)
	for _, p := range []struct {
		repo             *gitservice.Repo
		ws, name, remote string
	}{{&w.ra, w.wa.ID, "tools", "https://bitbucket.org/team/tools.git"}, {&w.rb, w.wb.ID, "games", "git@bitbucket.org:team/games.git"}} {
		dir := t.TempDir()
		if e = os.Mkdir(filepath.Join(dir, ".git"), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0600); e != nil {
			t.Fatal(e)
		}
		for _, sub := range []string{"objects", "refs/heads"} {
			if e = os.MkdirAll(filepath.Join(dir, ".git", sub), 0700); e != nil {
				t.Fatal(e)
			}
		}
		if e = os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[core]\nrepositoryformatversion = 0\nbare = false\n[remote \"origin\"]\nurl = "+p.remote+"\n"), 0600); e != nil {
			t.Fatal(e)
		}
		*p.repo, e = git.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: p.ws, Name: p.name, Path: dir, RemoteURL: &p.remote})
		if e != nil {
			t.Fatal(e)
		}
	}
	sessions := sessionsrepo.New(s)
	w.session, e = sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: w.wa.ID, Kind: sessionmodel.Connection, Provider: "shell", Title: "fixture", CWD: filepath.Join(w.ra.Path, "src", "deep"), CreatedBy: w.owner.ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	w.r, e = New(Options{Store: s, Sessions: sessions, Source: newTestGitRepoSource(s, gitservice.Options{GitBinary: filepath.Join(t.TempDir(), "never-execute-git"), Environment: []string{}}), LookupEnv: privateEnv})
	if e != nil {
		t.Fatal(e)
	}
	return w
}
func credential(u identity.User) auth.Context { return auth.Context{RealUser: u, EffectiveUser: u} }
func listed(message, needle string) bool {
	for _, line := range strings.Split(message, "\n") {
		if strings.HasPrefix(line, "- ") && strings.Contains(line, needle) {
			return true
		}
	}
	return false
}
func TestSourceCrossWorkspaceAndSessionCWDFallbackActualStore(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	a := credential(w.owner)
	a.ManagedSessionID = &w.session.ID
	for _, ref := range []string{"games", "team/games", "https://bitbucket.org/team/games.git"} {
		got, e := w.r.Resolve(ctx, a, &ref, nil)
		if e != nil || got.Entry.Repo.ID != w.rb.ID || got.Entry.WorkspaceName != "beta" {
			t.Fatal(got, e)
		}
	}
	all, e := w.r.Visible(ctx, w.owner, nil)
	if e != nil || len(all) != 2 {
		t.Fatal(all, e)
	}
	_, e = w.r.Resolve(ctx, a, ptr("games"), &w.wa.ID)
	kind(t, e, core.NotFound)
	got, e := w.r.Resolve(ctx, a, nil, nil)
	if e != nil || got.Entry.Repo.ID != w.ra.ID || got.MatchedBy != BySessionCWD {
		t.Fatal(got, e)
	}
	_, e = w.r.Resolve(ctx, credential(w.owner), nil, nil)
	kind(t, e, core.NotFound)
	if !listed(e.Error(), w.ra.ID) || !listed(e.Error(), w.rb.ID) {
		t.Fatal(e)
	}
	// Manager.Get is exactly sessionsrepo.Get. Both managed/MCP sessions select
	// actual DB cwd; managed credentials take precedence even when stale.
	a = credential(w.owner)
	a.MCPSessionID = &w.session.ID
	got, e = w.r.Resolve(ctx, a, ptr(" \t"), nil)
	if e != nil || got.MatchedBy != BySessionCWD {
		t.Fatal(got, e)
	}
	a.ManagedSessionID = ptr("missing")
	_, e = w.r.Resolve(ctx, a, nil, nil)
	kind(t, e, core.NotFound)
	if !strings.Contains(e.Error(), "no calling session") {
		t.Fatal(e)
	}
}
func TestSourceCannotResolveUnreadableWorkspaceOrWithoutGit(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, ref := range []string{"games", "team/games", w.rb.ID} {
		_, e := w.r.Resolve(ctx, credential(w.alice), &ref, nil)
		kind(t, e, core.NotFound)
		if listed(e.Error(), w.rb.ID) || strings.Contains(e.Error(), "beta") {
			t.Fatal(e)
		}
	}
	visible, e := w.r.Visible(ctx, w.alice, nil)
	if e != nil || len(visible) != 1 || visible[0].Repo.ID != w.ra.ID {
		t.Fatal(visible, e)
	}
	_, e = w.r.Resolve(ctx, credential(w.bob), ptr("tools"), nil)
	kind(t, e, core.Forbidden)
	// Root may discover repos outside workspace membership; withholding native
	// authority never erases source root feature/workspace-role visibility.
	root, e := identity.New(w.s).Create(ctx, "root", "fixture", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	all, e := w.r.Visible(auth.WithRequestCredential(ctx, auth.RequestCredential{Agent: true, RootWithheld: true}), root, nil)
	if e != nil || len(all) != 2 {
		t.Fatal(all, e)
	}
}
func TestSourcePinnedMCPResolutionNeverLeaksOutsidePin(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	a := credential(w.owner)
	a.MCPOnly = true
	a.MCPScope = &auth.MCPScope{WorkspaceID: &w.wa.ID, AllowWrites: true}
	for _, ref := range []string{"games", w.rb.ID} {
		_, e := w.r.Resolve(ctx, a, &ref, nil)
		kind(t, e, core.NotFound)
		if listed(e.Error(), w.rb.ID) {
			t.Fatal(e)
		}
	}
	_, e := w.r.Resolve(ctx, a, ptr("games"), &w.wb.ID)
	kind(t, e, core.Forbidden)
	if e.Error() != "forbidden: this token is scoped to workspace '"+w.wa.ID+"'" {
		t.Fatal(e)
	}
	got, e := w.r.Resolve(ctx, a, ptr("tools"), nil)
	if e != nil || got.Entry.Repo.ID != w.ra.ID {
		t.Fatal(got, e)
	}
}

func TestRegisteredPathNeedNotExistAndEffectiveUserControlsVisibility(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "never-created")
	repo, e := gitservice.NewStore(w.s).CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: w.wb.ID, Name: "missing-checkout", Path: missing})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(missing); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	for _, path := range []string{missing, missing + "/src/deep"} {
		got, e := w.r.Resolve(ctx, credential(w.owner), &path, nil)
		if e != nil || got.Entry.Repo.ID != repo.ID || got.MatchedBy != ByPath {
			t.Fatal(got, e)
		}
	}
	a := credential(w.owner)
	a.EffectiveUser = w.alice
	_, e = w.r.Resolve(ctx, a, &w.rb.ID, nil)
	kind(t, e, core.NotFound)
	if listed(e.Error(), w.rb.ID) {
		t.Fatal(e)
	}
}
func TestSourceWorkspaceNameFallbackAndRepoErrorsPreserved(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, e := w.s.Writer.ExecContext(ctx, `UPDATE workspaces SET created_at='bad' WHERE id=?`, w.wb.ID); e != nil {
		t.Fatal(e)
	}
	got, e := w.r.Resolve(ctx, credential(w.owner), &w.rb.ID, nil)
	if e != nil || got.Entry.WorkspaceName != w.wb.ID {
		t.Fatal(got, e)
	}
	if _, e = w.s.Writer.ExecContext(ctx, `UPDATE repos SET created_at='bad' WHERE id=?`, w.ra.ID); e != nil {
		t.Fatal(e)
	}
	_, e = w.r.Visible(ctx, w.owner, nil)
	kind(t, e, core.Internal)
	_, e = w.r.Visible(ctx, w.bob, nil)
	kind(t, e, core.Forbidden)
}
func TestSourceSessionPreferenceFilterAndPinErrorOrdering(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	duplicate, e := gitservice.NewStore(w.s).CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: w.wb.ID, Name: w.ra.Name, Path: t.TempDir(), RemoteURL: w.ra.RemoteURL})
	if e != nil {
		t.Fatal(e)
	}
	a := credential(w.owner)
	a.ManagedSessionID = &w.session.ID
	got, e := w.r.Resolve(ctx, a, ptr(w.ra.Name), nil)
	if e != nil || got.Entry.Repo.ID != w.ra.ID {
		t.Fatal(got, e)
	}
	got, e = w.r.Resolve(ctx, a, ptr(w.ra.Name), &w.wb.ID)
	if e != nil || got.Entry.Repo.ID != duplicate.ID {
		t.Fatal(got, e)
	}
	a = credential(w.bob)
	a.MCPScope = &auth.MCPScope{WorkspaceID: &w.wa.ID}
	_, e = w.r.Resolve(ctx, a, ptr(w.rb.ID), &w.wb.ID)
	kind(t, e, core.Forbidden)
	if !strings.Contains(e.Error(), "this token is scoped to workspace '") {
		t.Fatal(e)
	}
}

func TestSourceNonTildePathsNeverReadHomeEnvironment(t *testing.T) {
	lookup := func(string) (string, bool) {
		t.Fatal("source expand_tilde does not consult home for a non-tilde path")
		return "", false
	}
	if got, ok := NormalizePath("/a/../b/", lookup); !ok || got != "/a/../b" {
		t.Fatal(got, ok)
	}
}
