package apiclient

import (
	"context"
	"otto/internal/secrets"
	"testing"
)

func TestReviewOAuthTokenCommitPreservesAuthValueOrderAndAppendOrder(t *testing.T) {
	r := testRepo(t)
	store := secrets.NewFileStore(t.TempDir())
	ctx := context.Background()
	q := oauthSaved(t, r, store)
	if _, e := r.store.Writer.Exec(`UPDATE api_requests SET auth_json=? WHERE id=?`, `{"z":1,"type":"oauth2","grant":"authorization_code","a":2}`, q.ID); e != nil {
		t.Fatal(e)
	}
	s, e := r.SnapshotOAuthCredentials(ctx, "w1", q.ID, store)
	if e != nil {
		t.Fatal(e)
	}
	refresh := "synthetic-review-refresh"
	if e = r.CommitOAuthTokens(ctx, s, store, OAuthTokenSet{AccessToken: "synthetic-review-access", TokenType: "Bearer", RefreshToken: &refresh}); e != nil {
		t.Fatal(e)
	}
	var got string
	if e = r.store.Reader.QueryRow(`SELECT auth_json FROM api_requests WHERE id=?`, q.ID).Scan(&got); e != nil {
		t.Fatal(e)
	}
	ref := RequestSecretRef(q.ID)
	want := `{"z":1,"type":"oauth2","grant":"authorization_code","a":2,"access_token":{"$secret":"` + ref + `"},"token_type":"Bearer","refresh_token":{"$secret":"` + ref + `"}}`
	if got != want {
		t.Fatalf("source OAuth current Value + ordered inserted members lost: %s want %s", got, want)
	}
}
