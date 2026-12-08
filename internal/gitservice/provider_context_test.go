package gitservice

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"testing"
)

func TestSharedProviderAccountSelectionRetainsSourceOwnershipAndAmbiguity(t *testing.T) {
	store, user, _ := storeFixture(t)
	ctx := context.Background()
	account, e := store.CreateAccount(ctx, NewAccount{UserID: user, Provider: "github", Label: "private", Username: "fixture", TokenRef: "opaque"})
	if e != nil {
		t.Fatal(e)
	}
	selected, e := ResolveAccount(ctx, store, identity.User{ID: user}, nil, ptr("github"), ptr("https://github.com/team/repo.git"))
	if e != nil || selected == nil || *selected != account.ID {
		t.Fatal(selected, e)
	}
	_, e = ResolveAccount(ctx, store, identity.User{ID: "foreign"}, &account.ID, nil, nil)
	errorKind(t, e, core.Forbidden)
	selected, e = ResolveAccount(ctx, store, identity.User{ID: "foreign", IsRoot: true}, &account.ID, nil, nil)
	if e != nil || selected == nil || *selected != account.ID {
		t.Fatal(selected, e)
	}
	accounts := []Account{{ID: "one", Provider: "github", Namespace: ptr(" /Team/ ")}, {ID: "two", Provider: "github", Namespace: ptr("other")}}
	if got := PickAccount(accounts, "github", ptr("team/subgroup")); got == nil || got.ID != "one" {
		t.Fatal(got)
	}
	accounts[1].Namespace = ptr("team")
	if got := PickAccount(accounts, "github", ptr("team")); got != nil {
		t.Fatal("ambiguous source selection", got)
	}
}
func TestSharedProviderRefreshRetainsCASAndClearsForeignForgeAccount(t *testing.T) {
	store, user, ws := storeFixture(t)
	ctx := context.Background()
	account, e := store.CreateAccount(ctx, NewAccount{UserID: user, Provider: "github", Label: "private", Username: "fixture", TokenRef: "opaque"})
	if e != nil {
		t.Fatal(e)
	}
	repo, e := store.CreateRepo(ctx, NewRepo{WorkspaceID: ws, Name: "fixture", Path: t.TempDir(), RemoteURL: ptr("https://github.com/team/repo.git"), Provider: ptr("github"), GitAccountID: &account.ID})
	if e != nil {
		t.Fatal(e)
	}
	refreshed, e := RefreshRepoRemote(ctx, store, repo, ptr("git@github.com:team/repo.git"))
	if e != nil || refreshed.GitAccountID == nil {
		t.Fatal(refreshed, e)
	}
	_, e = RefreshRepoRemote(ctx, store, repo, ptr("https://gitlab.com/foreign/repo.git"))
	errorKind(t, e, core.Conflict)
	refreshed, e = RefreshRepoRemote(ctx, store, refreshed, ptr("https://gitlab.com/foreign/repo.git"))
	if e != nil || refreshed.GitAccountID != nil {
		t.Fatal(refreshed, e)
	}
}
func TestSharedProviderContextRejectsMissingRealDependencies(t *testing.T) {
	_, _, _, e := ResolveProviderContext(context.Background(), auth.Context{}, Repo{}, ProviderContextOptions{})
	if e == nil {
		t.Fatal("missing actual resolver dependencies accepted")
	}
}
