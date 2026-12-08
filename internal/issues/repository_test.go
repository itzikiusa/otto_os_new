package issues

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

func accountFixture(t *testing.T) (*state.Store, *Repository, string) {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "issues.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	user, err := identity.New(store).Create(context.Background(), "source-user", "unused", "Source", false)
	if err != nil {
		t.Fatal(err)
	}
	return store, NewRepository(store), user.ID
}
func accountTime(t *testing.T, s string) chronotime.Time {
	t.Helper()
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceIssueTokenExpiryRoundTrips(t *testing.T) {
	_, repo, user := accountFixture(t)
	ctx := context.Background()
	exp := accountTime(t, "2030-02-03T04:05:06+00:00")
	a, err := repo.CreateAccount(ctx, NewIssueAccount{UserID: user, Provider: Jira, Label: "jira", Email: "me@example.invalid", TokenRef: "fixture-ref", BaseURL: "https://fixture.atlassian.invalid", TokenExpiresAt: &exp})
	if err != nil || a.TokenExpiresAt == nil || *a.TokenExpiresAt != exp {
		t.Fatal(a, err)
	}
	updated, err := repo.UpdateAccount(ctx, a.ID, "jira", "me@example.invalid", "fixture-ref", "https://fixture.atlassian.invalid", nil)
	if err != nil || updated.TokenExpiresAt != nil {
		t.Fatal(updated, err)
	}
	exp2 := accountTime(t, "2030-02-13T04:05:06.123400+00:00")
	updated2, err := repo.UpdateAccount(ctx, a.ID, "jira", "me@example.invalid", "fixture-ref", "https://fixture.atlassian.invalid", &exp2)
	if err != nil || updated2.TokenExpiresAt == nil || *updated2.TokenExpiresAt != exp2 {
		t.Fatal(updated2, err)
	}
	all, err := repo.ListAllAccounts(ctx)
	if err != nil || len(all) != 1 || all[0].TokenExpiresAt == nil || *all[0].TokenExpiresAt != exp2 {
		t.Fatal(all, err)
	}
}
func TestSourceLinearAccountsStoreAlongsideJiraOnes(t *testing.T) {
	_, repo, user := accountFixture(t)
	ctx := context.Background()
	a, err := repo.CreateAccount(ctx, NewIssueAccount{UserID: user, Provider: Linear, Label: "linear", Email: "", TokenRef: "fixture-l", BaseURL: "https://linear.app"})
	if err != nil || a.Provider != Linear {
		t.Fatal(a, err)
	}
	mine, err := repo.ListAccounts(ctx, user)
	if err != nil || len(mine) != 1 || mine[0].Provider != Linear || mine[0].Email != "" {
		t.Fatal(mine, err)
	}
}
func TestAccountRepositoryOrderUnreadableRowsAndErrors(t *testing.T) {
	store, repo, user := accountFixture(t)
	ctx := context.Background()
	var ids []string
	for _, label := range []string{"later", "earlier", "bad-created", "bad-expiry"} {
		a, e := repo.CreateAccount(ctx, NewIssueAccount{UserID: user, Provider: Jira, Label: label, Email: "", TokenRef: "ref", BaseURL: ""})
		if e != nil {
			t.Fatal(e)
		}
		ids = append(ids, a.ID)
	}
	for i, stamp := range []string{"2026-02-01T00:00:00+00:00", "2026-01-01T00:00:00+00:00", "not-a-timestamp", "2026-03-01T00:00:00+00:00"} {
		if _, e := store.Writer.Exec("UPDATE issue_accounts SET created_at=? WHERE id=?", stamp, ids[i]); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := store.Writer.Exec("UPDATE issue_accounts SET token_expires_at='bad', api_base_url=NULL WHERE id=?", ids[3]); e != nil {
		t.Fatal(e)
	}
	all, e := repo.ListAccounts(ctx, user)
	if e != nil || len(all) != 2 || all[0].ID != ids[1] || all[1].ID != ids[0] {
		t.Fatal(all, e)
	}
	for _, id := range ids[2:] {
		_, e := repo.GetAccount(ctx, id)
		if e == nil || !strings.Contains(e.Error(), "bad timestamp") {
			t.Fatal("single get must not hide unreadable row", e)
		}
	}
	if _, e := store.Writer.Exec("UPDATE issue_accounts SET token_expires_at=NULL WHERE id=?", ids[3]); e != nil {
		t.Fatal(e)
	}
	a, e := repo.GetAccount(ctx, ids[3])
	if e != nil || a.BaseURL != "" {
		t.Fatal(a, e)
	}
	if e = repo.DeleteAccount(ctx, "absent"); e != nil {
		t.Fatal("source delete is idempotent", e)
	}
	_, e = repo.GetAccount(ctx, "absent")
	code, _ := core.AsProblem(e)
	if code != 404 {
		t.Fatal(e)
	}
}
func TestAccountModelSourceSerdeAndSecretOmission(t *testing.T) {
	raw := []byte(`["id","user","jira","Label","e","secretref","https://example.invalid",null,"2016-12-31T23:59:60.123400+00:00"]`)
	var a IssueAccount
	if e := json.Unmarshal(raw, &a); e != nil {
		t.Fatal(e)
	}
	encoded, e := json.Marshal(a)
	if e != nil || strings.Contains(string(encoded), "secretref") || strings.Contains(string(encoded), "token_ref") || !strings.Contains(string(encoded), "23:59:60.123400Z") {
		t.Fatal(string(encoded), e)
	}
	for _, raw := range []string{`{"id":"a","id":"b"}`, `["id","u","Jira","l","e","r","b",null,"2026-01-01T00:00:00Z"]`, `{"id":"\ud800"}`} {
		if e := json.Unmarshal([]byte(raw), &a); e == nil {
			t.Fatal("accepted invalid source model", raw)
		}
	}
}
