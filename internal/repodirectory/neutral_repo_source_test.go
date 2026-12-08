package repodirectory

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type stubRepoSource struct {
	repos      []Repo
	toplevel   map[string]string
	origin     map[string]string
	probeCalls atomic.Int32
}

func (s *stubRepoSource) ListAllRepos(context.Context) ([]Repo, error) {
	return append([]Repo(nil), s.repos...), nil
}

func (s *stubRepoSource) CheckoutToplevel(_ context.Context, path string) (string, error) {
	s.probeCalls.Add(1)
	if top, ok := s.toplevel[path]; ok {
		return top, nil
	}
	return "", errGitRuntimeUnavailable
}

func (s *stubRepoSource) CheckoutOriginURL(_ context.Context, toplevel string) (string, error) {
	s.probeCalls.Add(1)
	if u, ok := s.origin[toplevel]; ok {
		return u, nil
	}
	return "", errGitRuntimeUnavailable
}

func TestRepoDirectoryInstalledAndNeutralSourceBoundary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "rd-boundary.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	users := identity.New(db)
	owner, err := users.Create(ctx, "rd-owner", "unused", "RD Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	denied, err := users.Create(ctx, "rd-denied", "unused", "RD Denied", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := access.NewGrantsRepo(db).SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.Git, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	wsDir := t.TempDir()
	ws, err := workspaces.New(db).Create(ctx, "RD Workspace", wsDir, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	sessions := sessionsrepo.New(db)
	remote := "https://github.com/acme/demo.git"
	unregistered := t.TempDir()
	if err := os.MkdirAll(unregistered, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Installed RepoSource resolves by ID, remote, and CheckoutToplevel/CheckoutOriginURL fallback.
	stub := &stubRepoSource{
		repos:    []Repo{{ID: "repo-1", WorkspaceID: ws.ID, Name: "demo", Path: wsDir, RemoteURL: &remote}},
		toplevel: map[string]string{unregistered: unregistered},
		origin:   map[string]string{unregistered: remote},
	}
	installed, err := New(Options{Store: db, Sessions: sessions, Source: stub, LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	ref := "demo"
	got, err := installed.Resolve(ctx, auth.Context{RealUser: owner, EffectiveUser: owner}, &ref, nil)
	if err != nil || got.Entry.Repo.ID != "repo-1" || got.MatchedBy != ByName {
		t.Fatalf("installed name resolve failed: %+v err=%v", got, err)
	}
	gotProbe, err := installed.Resolve(ctx, auth.Context{RealUser: owner, EffectiveUser: owner}, &unregistered, nil)
	if err != nil || gotProbe.Entry.Repo.ID != "repo-1" || gotProbe.MatchedBy != ByRemote || stub.probeCalls.Load() != 2 {
		t.Fatalf("installed checkout fallback failed: %+v calls=%d err=%v", gotProbe, stub.probeCalls.Load(), err)
	}

	// 2. Neutral RepoSource (explicit or omitted default) preserves git:view & workspace-pin 403
	// guards while returning empty Visible and clean NotFound without spawning Git.
	for name, opt := range map[string]Options{
		"explicit-neutral": {Store: db, Sessions: sessions, Source: NewNeutralRepoSource(), LookupEnv: func(string) (string, bool) { return "", false }},
		"omitted-default":  {Store: db, Sessions: sessions, LookupEnv: func(string) (string, bool) { return "", false }},
	} {
		t.Run(name, func(t *testing.T) {
			neutral, err := New(opt)
			if err != nil {
				t.Fatal(err)
			}
			// User without git:view still gets Forbidden.
			if _, err := neutral.Visible(ctx, denied, nil); err == nil {
				t.Fatal("expected git:view Forbidden under neutral source")
			}
			entries, err := neutral.Visible(ctx, owner, nil)
			if err != nil || len(entries) != 0 {
				t.Fatalf("expected empty visible list under neutral source, got %+v err=%v", entries, err)
			}
			_, err = neutral.Resolve(ctx, auth.Context{RealUser: owner, EffectiveUser: owner}, &ref, nil)
			kind(t, err, core.NotFound)
		})
	}
}
