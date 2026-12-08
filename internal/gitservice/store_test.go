package gitservice

import (
	"context"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func storeFixture(t *testing.T) (*Store, string, string) {
	t.Helper()
	ctx := context.Background()
	database, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	user, err := identity.New(database).Create(ctx, "fixture", "unused-hash", "Fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(database).Create(ctx, "Fixture", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return NewStore(database), user.ID, ws.ID
}
func TestStoreCanonicalRepoIdentityAndBindingCompareAndSwap(t *testing.T) {
	store, user, workspace := storeFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	account, err := store.CreateAccount(ctx, NewAccount{UserID: user, Provider: "github", Label: "Fixture", Username: "fixture", TokenRef: "opaque-only"})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := store.CreateRepo(ctx, NewRepo{WorkspaceID: workspace, Name: "first", Path: root, RemoteURL: ptr("https://github.com/one/repo.git"), Provider: ptr("github"), GitAccountID: &account.ID})
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := store.CreateRepo(ctx, NewRepo{WorkspaceID: workspace, Name: "second", Path: root + "/"})
	if err != nil || duplicate.ID != repo.ID {
		t.Fatalf("duplicate=%+v %v", duplicate, err)
	}
	refreshed, err := store.RefreshBinding(ctx, repo, ptr("https://github.com/two/repo.git"), ptr("github"), true)
	if err != nil || refreshed.GitAccountID == nil {
		t.Fatalf("refresh=%+v %v", refreshed, err)
	}
	_, err = store.RefreshBinding(ctx, repo, ptr("https://github.com/old/repo.git"), ptr("github"), true)
	errorKind(t, err, core.Conflict)
	if err := store.DeleteRepo(ctx, repo.ID); err != nil {
		t.Fatal(err)
	}
	_, err = store.GetRepo(ctx, repo.ID)
	errorKind(t, err, core.NotFound)
}
func TestAccountDeleteUnbindsReposAndNeverReturnsToken(t *testing.T) {
	store, user, workspace := storeFixture(t)
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, NewAccount{UserID: user, Provider: "github", Label: "Fixture", Username: "fixture", TokenRef: "opaque-only"})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := store.CreateRepo(ctx, NewRepo{WorkspaceID: workspace, Name: "repo", Path: t.TempDir(), GitAccountID: &account.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAccount(ctx, account.ID); err != nil {
		t.Fatal(err)
	}
	repo, err = store.GetRepo(ctx, repo.ID)
	if err != nil || repo.GitAccountID != nil {
		t.Fatalf("repo=%+v %v", repo, err)
	}
	accounts, err := store.ListAccounts(ctx, user)
	if err != nil || len(accounts) != 0 {
		t.Fatalf("accounts=%+v %v", accounts, err)
	}
}
