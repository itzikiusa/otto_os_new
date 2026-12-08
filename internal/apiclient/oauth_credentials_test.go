package apiclient

import (
	"context"
	"encoding/json"
	"otto/internal/secrets"
	"strings"
	"testing"
)

func oauthSaved(t *testing.T, r *Repository, store secrets.SecretStore) Request {
	t.Helper()
	q, e := r.SaveSecureRequest(context.Background(), "w1", "", UpsertRequest{Name: "OAuth private", Method: "GET", URL: "https://api.example/test", Auth: map[string]any{"type": "oauth2", "grant": "authorization_code", "client_id": "public-client", "client_secret": "private-fixture-client", "refresh_token": "prior-refresh", "authorization_url": "https://auth.example/start", "token_url": "https://auth.example/token"}}, store)
	if e != nil {
		t.Fatal(e)
	}
	return q
}
func TestOAuthCredentialSnapshotAndTokenCommitUseActualGuardedStore(t *testing.T) {
	r := testRepo(t)
	store := secrets.NewFileStore(t.TempDir())
	ctx := context.Background()
	q := oauthSaved(t, r, store)
	snapshot, e := r.SnapshotOAuthCredentials(ctx, "w1", q.ID, store)
	if e != nil {
		t.Fatal(e)
	}
	resolved, e := r.ResolveOAuthCredentials(ctx, snapshot, store)
	if e != nil {
		t.Fatal(e)
	}
	if resolved["client_secret"] != "private-fixture-client" {
		t.Fatal("credentialnotresolved")
	}
	refresh := "next-private-refresh"
	if e = r.CommitOAuthTokens(ctx, snapshot, store, OAuthTokenSet{AccessToken: "private-access", TokenType: "Bearer", RefreshToken: &refresh}); e != nil {
		t.Fatal(e)
	}
	next, e := r.GetRequest(ctx, "w1", q.ID)
	if e != nil {
		t.Fatal(e)
	}
	a := next.Auth.(map[string]any)
	if ref, ok := MarkerRef(a["access_token"]); !ok || ref != RequestSecretRef(q.ID) {
		t.Fatal("tokennotmarked")
	}
	raw, ok, e := store.Get(RequestSecretRef(q.ID))
	if e != nil || !ok {
		t.Fatal(e)
	}
	var blob map[string]string
	if e = json.Unmarshal([]byte(raw), &blob); e != nil || blob["access_token"] != "private-access" || blob["refresh_token"] != refresh || blob["client_secret"] != "private-fixture-client" {
		t.Fatal("credentialpersistencemismatch")
	}
	var saved string
	if e = r.store.Reader.QueryRow(`SELECT auth_json FROM api_requests WHERE id=?`, q.ID).Scan(&saved); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(saved, "private-access") || strings.Contains(saved, refresh) {
		t.Fatal("secretpersistedinSQL")
	}
}
func TestOAuthCredentialChangesCannotBeOverwritten(t *testing.T) {
	for _, kind := range []string{"auth", "revision", "secret", "removed"} {
		t.Run(kind, func(t *testing.T) {
			r := testRepo(t)
			store := secrets.NewFileStore(t.TempDir())
			ctx := context.Background()
			q := oauthSaved(t, r, store)
			snapshot, e := r.SnapshotOAuthCredentials(ctx, "w1", q.ID, store)
			if e != nil {
				t.Fatal(e)
			}
			switch kind {
			case "auth":
				_, e = r.store.Writer.Exec(`UPDATE api_requests SET auth_json='{"type":"oauth2","client_id":"changed"}' WHERE id=?`, q.ID)
			case "revision":
				_, e = r.store.Writer.Exec(`UPDATE api_requests SET updated_at='2026-01-01T00:00:00Z' WHERE id=?`, q.ID)
			case "secret":
				e = store.Put(RequestSecretRef(q.ID), `{"client_secret":"changed-private"}`)
			case "removed":
				_, e = r.store.Writer.Exec(`DELETE FROM api_requests WHERE id=?`, q.ID)
			}
			if e != nil {
				t.Fatal(e)
			}
			if e = r.CommitOAuthTokens(ctx, snapshot, store, OAuthTokenSet{AccessToken: "must-not-save", TokenType: "Bearer"}); e == nil {
				t.Fatal("changedcredentialsoverwritten")
			}
			raw, _, _ := store.Get(RequestSecretRef(q.ID))
			if strings.Contains(raw, "must-not-save") {
				t.Fatal("failedcommitmutatedsecret")
			}
		})
	}
}
func TestOAuthSQLCommitFailureRestoresPreviousBlob(t *testing.T) {
	r := testRepo(t)
	store := secrets.NewFileStore(t.TempDir())
	ctx := context.Background()
	q := oauthSaved(t, r, store)
	snapshot, e := r.SnapshotOAuthCredentials(ctx, "w1", q.ID, store)
	if e != nil {
		t.Fatal(e)
	}
	before, _, _ := store.Get(RequestSecretRef(q.ID))
	canceled, cancel := context.WithCancel(ctx)
	hook := &oauthCancelStore{SecretStore: store, afterPut: cancel}
	if e = r.CommitOAuthTokens(canceled, snapshot, hook, OAuthTokenSet{AccessToken: "failed-private-access", TokenType: "Bearer"}); e == nil {
		t.Fatal("canceledcommitaccepted")
	}
	after, _, _ := store.Get(RequestSecretRef(q.ID))
	if after != before {
		t.Fatal("commitrollbacklostpriorcredentials")
	}
	saved, e := r.GetRequest(ctx, "w1", q.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := saved.Auth.(map[string]any)["access_token"]; ok {
		t.Fatal("SQLcommitwasnotrolledback")
	}
}

type oauthCancelStore struct {
	secrets.SecretStore
	afterPut func()
}

func (s *oauthCancelStore) Put(k, v string) error {
	if e := s.SecretStore.Put(k, v); e != nil {
		return e
	}
	if s.afterPut != nil {
		f := s.afterPut
		s.afterPut = nil
		f()
	}
	return nil
}
func TestOAuthAuthEqualityRetainsSourceNumberKinds(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{{`{"n":1.0}`, `{"n":1}`, false}, {`{"n":1e0}`, `{"n":1.0}`, true}, {`{"n":-0.0}`, `{"n":0.0}`, true}, {`{"n":18446744073709551615}`, `{"n":18446744073709551614}`, false}} {
		var a, b any
		if e := decodeWireValue([]byte(c.a), &a); e != nil {
			t.Fatal(e)
		}
		if e := decodeWireValue([]byte(c.b), &b); e != nil {
			t.Fatal(e)
		}
		e := UnchangedOAuthAuth(a, b)
		if (e == nil) != c.same {
			t.Fatal(c, e)
		}
	}
}

func TestOAuthMarkerAndStartSnapshotKeepWorkspaceRefusals(t *testing.T) {
	r := testRepo(t)
	store := secrets.NewFileStore(t.TempDir())
	q := oauthSaved(t, r, store)
	marker := map[string]any{"$secret": RequestSecretRef(q.ID)}
	if _, e := r.ResolveOAuthMarker(context.Background(), "w2", marker, "client_secret", store); e == nil || e.Error() != "not found: not in this workspace" {
		t.Fatal("foreignmarker", e)
	}
	if _, e := r.SnapshotOAuthCredentials(context.Background(), "w2", q.ID, store); e == nil || e.Error() != "not found: request" {
		t.Fatal("foreignflow", e)
	}
	for _, c := range []struct {
		v    any
		want string
	}{{false, "invalid: password must be a string or a $secret marker"}, {map[string]any{"$secret": "wrong"}, "invalid: password has an unsupported secret ref"}} {
		if _, e := r.ResolveOAuthMarker(context.Background(), "w1", c.v, "password", store); e == nil || e.Error() != c.want {
			t.Fatal(e)
		}
	}
}
func TestSourceChangedAuthorizationIsNotOverwritten(t *testing.T) {
	if UnchangedOAuthAuth(map[string]any{"client_id": "new"}, map[string]any{"client_id": "old"}) == nil {
		t.Fatal("authchangeaccepted")
	}
	if e := UnchangedOAuthAuth(map[string]any{"client_id": "same"}, map[string]any{"client_id": "same"}); e != nil {
		t.Fatal(e)
	}
}

func TestOAuthSharedSecretBlobReadersKeepStrictSourceStringMaps(t *testing.T) {
	store := secrets.NewFileStore(t.TempDir())
	for _, c := range []struct {
		name, raw string
		valid     bool
		value     string
	}{{"lonesurrogate", `{"secret":"\ud800"}`, false, ""}, {"nonBMP", `{"secret":"\ud83d\ude00"}`, true, "😀"}, {"null", `null`, false, ""}, {"nonstring", `{"secret":1}`, false, ""}, {"duplicate", `{"secret":"old","secret":"last"}`, true, "last"}, {"literalbackslash", `{"secret":"\\ud800"}`, true, `\ud800`}} {
		t.Run(c.name, func(t *testing.T) {
			if e := store.Put("private.oauth.fixture", c.raw); e != nil {
				t.Fatal(e)
			}
			checked, e := loadBlobChecked(store, "private.oauth.fixture")
			if (e == nil) != c.valid {
				t.Fatal("checkedsourcevalidation", e)
			}
			lenient := loadBlob(store, "private.oauth.fixture")
			if c.valid {
				if checked["secret"] != c.value || lenient["secret"] != c.value {
					t.Fatal("validmapchanged")
				}
			} else if len(lenient) != 0 {
				t.Fatal("lenientcorruptmapnotempty")
			}
		})
	}
}

func TestOAuthOffendingTokenHostUsesSourceCanonicalProjection(t *testing.T) {
	r := testRepo(t)
	store := secrets.NewFileStore(t.TempDir())
	q := oauthSaved(t, r, store)
	marker := map[string]any{"$secret": RequestSecretRef(q.ID)}
	for _, c := range []struct{ target, want string }{
		{"https://BÜCHER.de/token", "xn--bcher-kva.de"},
		{"https://[::1]:443/token", "[::1]"},
		{"http://2130706433/token", "127.0.0.1"},
		{"custom://UPPER.test/token", "upper.test"},
	} {
		got := r.UnboundOAuthSecretHost(context.Background(), "w1", c.target, marker)
		if got == nil || *got != c.want {
			t.Fatalf("target %q host %v want %q", c.target, got, c.want)
		}
	}
	if !OAuthTokenURLBound("custom://UPPER.test/token", "custom://upper.test/else") {
		t.Fatal("source ASCII-folds non-special URL host identity")
	}
}

func TestOAuthCommitWithoutRefreshTokenPreservesExistingRefreshAndClientSecret(t *testing.T) {
	r := testRepo(t)
	store := secrets.NewFileStore(t.TempDir())
	ctx := context.Background()
	q := oauthSaved(t, r, store)
	snapshot, e := r.SnapshotOAuthCredentials(ctx, "w1", q.ID, store)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.CommitOAuthTokens(ctx, snapshot, store, OAuthTokenSet{AccessToken: "fresh-access", TokenType: "Bearer", RefreshToken: nil}); e != nil {
		t.Fatal(e)
	}
	raw, ok, e := store.Get(RequestSecretRef(q.ID))
	if e != nil || !ok {
		t.Fatal(e)
	}
	var blob map[string]string
	if e = json.Unmarshal([]byte(raw), &blob); e != nil {
		t.Fatal(e)
	}
	if blob["access_token"] != "fresh-access" || blob["refresh_token"] != "prior-refresh" || blob["client_secret"] != "private-fixture-client" {
		t.Fatalf("expected prior refresh_token and client_secret preserved, got %+v", blob)
	}
	saved, e := r.GetRequest(ctx, "w1", q.ID)
	if e != nil {
		t.Fatal(e)
	}
	a := saved.Auth.(map[string]any)
	for _, member := range []string{"access_token", "refresh_token", "client_secret"} {
		if ref, marked := MarkerRef(a[member]); !marked || ref != RequestSecretRef(q.ID) {
			t.Fatalf("expected %s marker for %s, got %+v", member, q.ID, a[member])
		}
	}
}

type oauthCreateCaptureStore struct {
	secrets.SecretStore
	putKey   string
	afterPut func()
}

func (s *oauthCreateCaptureStore) Put(k, v string) error {
	s.putKey = k
	if err := s.SecretStore.Put(k, v); err != nil {
		return err
	}
	if s.afterPut != nil {
		f := s.afterPut
		s.afterPut = nil
		f()
	}
	return nil
}

func TestOAuthDuplicateRejectsForeignSecretMarkersAndCreateFailureCleansBlob(t *testing.T) {
	r := testRepo(t)
	store := secrets.NewFileStore(t.TempDir())
	ctx := context.Background()
	q := oauthSaved(t, r, store)

	// Duplicating a saved OAuth2 request with its original $secret markers must fail (no secret grafting).
	if _, err := r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{
		Name:   "Duplicate OAuth",
		Method: q.Method,
		URL:    q.URL,
		Auth:   q.Auth,
	}, store); err == nil || !strings.Contains(err.Error(), "foreign secret ref") {
		t.Fatalf("expected foreign secret ref error on duplicate, got %v", err)
	}

	// Failed create after secret write must delete the orphaned Keychain entry.
	canceled, cancel := context.WithCancel(ctx)
	hook := &oauthCreateCaptureStore{SecretStore: store, afterPut: cancel}
	if _, err := r.SaveSecureRequest(canceled, "w1", "", UpsertRequest{
		Name:   "Aborted OAuth",
		Method: "GET",
		URL:    "https://api.example/test",
		Auth:   map[string]any{"type": "oauth2", "client_secret": "must-not-orphan"},
	}, hook); err == nil {
		t.Fatal("expected canceled create to fail")
	}
	if hook.putKey == "" {
		t.Fatal("expected secret blob write before SQL failure")
	}
	if _, ok, err := store.Get(hook.putKey); err != nil || ok {
		t.Fatalf("orphaned secret blob remained after failed create: ok=%v err=%v", ok, err)
	}
}
