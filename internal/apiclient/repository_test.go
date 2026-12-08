package apiclient

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func testRepo(t *testing.T) *Repository {
	t.Helper()
	ctx := context.Background()
	s, err := featureTemplate.Clone(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	err = s.WithWrite(ctx, func(tx *sql.Tx) error {
		for _, id := range []string{"w1", "w2"} {
			if _, err := tx.ExecContext(ctx, "INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?,?,?)", id, id, "/synthetic", "2026-01-01T00:00:00Z"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewRepository(s)
}
func TestRepositoryCollectionsWorkspaceCyclesAndCascade(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	a, e := r.SaveCollection(ctx, "w1", "", UpsertCollection{Name: "Root"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.SaveCollection(ctx, "w1", "", UpsertCollection{Name: "Child", ParentID: &a.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.SaveCollection(ctx, "w1", a.ID, UpsertCollection{Name: "Cycle", ParentID: &b.ID}); e == nil {
		t.Fatal("cycle accepted")
	}
	if _, e = r.SaveCollection(ctx, "w2", "", UpsertCollection{Name: "Foreign", ParentID: &a.ID}); e == nil {
		t.Fatal("crossworkspace parent accepted")
	}
	q, e := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Q", Method: "GET", URL: "https://fixture.test", CollectionID: &b.ID})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteCollection(ctx, "w1", a.ID); e != nil {
		t.Fatal(e)
	}
	q, e = r.GetRequest(ctx, "w1", q.ID)
	if e != nil || q.CollectionID != nil {
		t.Fatal(q, e)
	}
	if _, e = r.GetRequest(ctx, "w2", q.ID); e == nil {
		t.Fatal("foreign request disclosed")
	}
}
func TestRepositoryRequestPatchAndScalarProjection(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	q, e := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "One", Method: "POST", URL: "https://fixture.test", Body: "large body", BodyMode: "raw", Auth: map[string]any{"type": "bearer", "token": map[string]any{"$secret": "otto.api.request.synthetic"}}, Extras: map[string]any{"scripts": map[string]any{"pre": "private"}}})
	if e != nil {
		t.Fatal(e)
	}
	q, e = r.SaveRequest(ctx, "w1", q.ID, UpsertRequest{Name: "Rename", Method: "POST", URL: q.URL})
	if e != nil || q.Auth == nil || q.Extras == nil {
		t.Fatal(q, e)
	}
	summaries, e := r.ListRequestSummaries(ctx, "w1", nil)
	if e != nil || len(summaries) != 1 {
		t.Fatal(summaries, e)
	}
	raw, _ := json.Marshal(summaries)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "$secret") || strings.Contains(string(raw), "large body") {
		t.Fatal(string(raw))
	}
	if summaries[0].AuthType != "bearer" || summaries[0].Name != "Rename" {
		t.Fatal(summaries)
	}
}
func TestAuthSecretsSourceOwnershipAndRedaction(t *testing.T) {
	own := "otto.api.request.r1"
	auth := map[string]any{"type": "oauth2", "client_id": "public", "client_secret": "synthetic", "access_token": map[string]any{"$secret": own}}
	marked, blob, e := SplitAuthSecrets(auth, own, map[string]string{"access_token": "retained"})
	if e != nil || blob["client_secret"] != "synthetic" || blob["access_token"] != "retained" {
		t.Fatal(marked, blob, e)
	}
	if !reflect.DeepEqual(RedactAuth(marked), map[string]any{"type": "oauth2", "client_id": "public", "client_secret": "***", "access_token": "***"}) {
		t.Fatal(RedactAuth(marked))
	}
	if _, _, e = SplitAuthSecrets(map[string]any{"type": "bearer", "token": map[string]any{"$secret": "otto.api.request.other"}}, own, nil); e == nil {
		t.Fatal("grafted marker accepted")
	}
	if !reflect.DeepEqual(auth["client_secret"], "synthetic") {
		t.Fatal("caller mutated")
	}
	if got := ScrubString("synthetic synthetic", []string{"synthetic"}); got != "*** ***" {
		t.Fatal(got)
	}
}

func TestSourceShortSecretsAndEnvironmentLifecycle(t *testing.T) {
	if got := ScrubString("abc abcd", []string{"abc", "abcd"}); got != "abc ***" {
		t.Fatal(got)
	}
	r := testRepo(t)
	ctx := context.Background()
	vault := &memorySecrets{values: map[string]string{}}
	keys := []string{"TOKEN"}
	env, e := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{Name: "Dev", Variables: map[string]any{"TOKEN": "must-not-persist", "host": "https://fixture.test"}, SecretKeys: &keys, SecretValues: map[string]string{"TOKEN": "synthetic-secret"}}, vault)
	if e != nil {
		t.Fatal(e)
	}
	if m := env.Variables.(map[string]any); len(m) != 1 || m["host"] != "https://fixture.test" {
		t.Fatal(m)
	}
	env, e = r.SaveEnvironment(ctx, "w1", env.ID, UpsertEnvironment{Name: "Renamed", Variables: map[string]any{}, SecretRenames: map[string]string{"TOKEN": "RENAMED"}}, vault)
	if e != nil || len(env.SecretKeys) != 1 || env.SecretKeys[0] != "TOKEN" {
		t.Fatal(env, e)
	}
	keys = []string{"RENAMED"}
	env, e = r.SaveEnvironment(ctx, "w1", env.ID, UpsertEnvironment{Name: "Renamed", Variables: map[string]any{}, SecretKeys: &keys, SecretRenames: map[string]string{"TOKEN": "RENAMED"}}, vault)
	if e != nil {
		t.Fatal(e)
	}
	vars, e := r.ResolveEnvironment(ctx, "w1", &env.ID, vault)
	if e != nil || vars["RENAMED"] != "synthetic-secret" {
		t.Fatal(vars, e)
	}
	if _, e = r.ResolveEnvironment(ctx, "w2", &env.ID, vault); e == nil {
		t.Fatal("foreign env resolved")
	}
	if e = r.ActivateEnvironment(ctx, "w1", env.ID); e != nil {
		t.Fatal(e)
	}
	vars, e = r.ResolveEnvironment(ctx, "w1", nil, vault)
	if e != nil || vars["RENAMED"] != "synthetic-secret" {
		t.Fatal(vars, e)
	}
	empty := []string{}
	env, e = r.SaveEnvironment(ctx, "w1", env.ID, UpsertEnvironment{Name: "Cleared", Variables: map[string]any{}, SecretKeys: &empty}, vault)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok, _ := vault.Get(EnvironmentSecretRef(env.ID)); ok {
		t.Fatal("removed secret retained")
	}
}

type memorySecrets struct{ values map[string]string }

func (s *memorySecrets) Get(k string) (string, bool, error) { v, ok := s.values[k]; return v, ok, nil }
func (s *memorySecrets) Put(k, v string) error              { s.values[k] = v; return nil }
func (s *memorySecrets) Delete(k string) error              { delete(s.values, k); return nil }

func TestSavedRequestSecretBlobNeverInSQLiteAndNullKeeps(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	vault := &memorySecrets{values: map[string]string{}}
	q, e := r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{Name: "Secret", Method: "GET", URL: "https://fixture.test", Auth: map[string]any{"type": "bearer", "token": "synthetic-token"}}, vault)
	if e != nil {
		t.Fatal(e)
	}
	ref, ok := MarkerRef(q.Auth.(map[string]any)["token"])
	if !ok || ref != RequestSecretRef(q.ID) {
		t.Fatal(q.Auth)
	}
	var stored string
	if e = r.store.Reader.QueryRow("SELECT auth_json FROM api_requests WHERE id=?", q.ID).Scan(&stored); e != nil || strings.Contains(stored, "synthetic-token") {
		t.Fatal(stored, e)
	}
	q, e = r.SaveSecureRequest(ctx, "w1", q.ID, UpsertRequest{Name: "Rename", Method: "GET", URL: q.URL}, vault)
	if e != nil {
		t.Fatal(e)
	}
	raw, ok, _ := vault.Get(ref)
	if !ok || !strings.Contains(raw, "synthetic-token") {
		t.Fatal(raw, ok)
	}
	if _, e = r.SaveSecureRequest(ctx, "w2", "", UpsertRequest{Name: "Grafted", Method: "GET", URL: q.URL, Auth: q.Auth}, vault); e == nil {
		t.Fatal("grafted marker accepted")
	}
	if e = r.DeleteRequest(ctx, "w1", q.ID, vault); e != nil {
		t.Fatal(e)
	}
	if _, ok, _ := vault.Get(ref); ok {
		t.Fatal("deleted blob retained")
	}
}

func TestCredentialReadFailuresAndSQLFailurePreserveBlob(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	vault := &memorySecrets{values: map[string]string{}}
	q, e := r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{Name: "Original", Method: "GET", URL: "https://fixture.test", Auth: map[string]any{"type": "bearer", "token": "original-value"}}, vault)
	if e != nil {
		t.Fatal(e)
	}
	ref := RequestSecretRef(q.ID)
	before := vault.values[ref]
	if _, e = r.SaveSecureRequest(ctx, "w1", q.ID, UpsertRequest{Name: "Bad", Method: "GET", URL: q.URL, Auth: map[string]any{"type": "bearer", "token": "replacement"}, Extras: []any{}}, vault); e == nil || vault.values[ref] != before {
		t.Fatal("failed SQL/validation replaced credentials", e)
	}
	if _, e = r.store.Writer.Exec(`CREATE TRIGGER fail_api_update BEFORE UPDATE ON api_requests WHEN NEW.name='FailSQL' BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`); e != nil {
		t.Fatal(e)
	}
	if _, e = r.SaveSecureRequest(ctx, "w1", q.ID, UpsertRequest{Name: "FailSQL", Method: "GET", URL: q.URL, Auth: map[string]any{"type": "bearer", "token": "replacement"}}, vault); e == nil || vault.values[ref] != before {
		t.Fatal("SQL failure did not restore blob", e)
	}
	vault.values[ref] = "corrupt"
	if _, e = r.SaveSecureRequest(ctx, "w1", q.ID, UpsertRequest{Name: "Bad", Method: "GET", URL: q.URL, Auth: map[string]any{"type": "bearer", "token": "replacement"}}, vault); e == nil || vault.values[ref] != "corrupt" {
		t.Fatal("corrupt secret overwritten", e)
	}
}

func TestAutomationAndHistoryWorkspaceOwnership(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	a, e := r.SaveAutomation(ctx, "w1", "", UpsertAutomation{Name: "Flow", Steps: []any{map[string]any{"request_id": "synthetic"}}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetAutomation(ctx, "w2", a.ID); e == nil {
		t.Fatal("foreign automation disclosed")
	}
	rows, e := r.ListAutomations(ctx, "w1")
	if e != nil || len(rows) != 1 || rows[0].Name != "Flow" {
		t.Fatal(rows, e)
	}
	if e = r.DeleteAutomation(ctx, "w2", a.ID); e == nil {
		t.Fatal("foreign automation deleted")
	}
	if e = r.DeleteAutomation(ctx, "w1", a.ID); e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct{ ID, Wid, Source string }{{"h1", "w1", "human"}, {"h2", "w1", "agent"}, {"h3", "w2", "human"}} {
		_, e = r.store.Writer.Exec(`INSERT INTO api_history(id,workspace_id,method,url,status,duration_ms,request_json,response_json,executed_at) VALUES(?,?,'GET','https://fixture.test',200,1,?,'{"body":"private"}','2026-01-01T00:00:00Z')`, c.ID, c.Wid, `{"source":{"kind":"`+c.Source+`"},"request_id":"r1"}`)
		if e != nil {
			t.Fatal(e)
		}
	}
	history, e := r.ListHistory(ctx, "w1", HistoryQuery{Limit: 100, Source: "agent", RequestID: "r1"})
	if e != nil || len(history) != 1 || history[0].ID != "h2" {
		t.Fatal(history, e)
	}
	if _, e = r.GetHistory(ctx, "w2", "h1"); e == nil {
		t.Fatal("foreign history disclosed")
	}
	if e = r.ClearHistory(ctx, "w1"); e != nil {
		t.Fatal(e)
	}
	history, e = r.ListHistory(ctx, "w2", HistoryQuery{})
	if e != nil || len(history) != 1 {
		t.Fatal(history, e)
	}
}

func TestHistoryLiteralSearchAndStableOrder(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b"} {
		if _, err := r.store.Writer.Exec(`INSERT INTO api_history(id,workspace_id,method,url,request_json,response_json,executed_at) VALUES(?,'w1','GET','https://fixture.test/a_b','{}','{}','2026-01-01T00:00:00Z')`, id); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := r.ListHistory(ctx, "w1", HistoryQuery{Q: "a_b"})
	if err != nil || len(rows) != 2 || rows[0].ID != "b" {
		t.Fatal(rows, err)
	}
	rows, err = r.ListHistory(ctx, "w1", HistoryQuery{Q: "a%b"})
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	rows, err = r.ListHistory(ctx, "w1", HistoryQuery{Source: "unknown"})
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestCollectionValidationPrecedesCredentialWrites(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	vault := &memorySecrets{values: map[string]string{}}
	foreign, e := r.SaveCollection(ctx, "w2", "", UpsertCollection{Name: "Foreign"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{Name: "Q", Method: "GET", URL: "https://fixture.test", CollectionID: &foreign.ID, Auth: map[string]any{"type": "bearer", "token": "synthetic"}}, vault)
	if e == nil || len(vault.values) != 0 {
		t.Fatal("invalid parent wrote credentials", e, len(vault.values))
	}
}

func TestSecureRequestProvenanceMergesInsideGuard(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	vault := &memorySecrets{values: map[string]string{}}
	old, e := r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{Name: "Q", Method: "GET", URL: "https://fixture.test", Extras: map[string]any{"docs_md": "old"}}, vault)
	if e != nil {
		t.Fatal(e)
	}
	unlock := guardRequest(old.ID)
	ready := make(chan struct{})
	done := make(chan struct {
		row Request
		err error
	}, 1)
	session := "fixture-session"
	go func() {
		close(ready)
		row, err := r.SaveSecureRequestWithProvenance(ctx, "w1", old.ID, UpsertRequest{Name: "Q", Method: "GET", URL: "https://fixture.test"}, vault, &RequestProvenance{Agent: true, SessionID: &session})
		done <- struct {
			row Request
			err error
		}{row, err}
	}()
	<-ready
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "UPDATE api_requests SET extras_json=? WHERE id=?", `{"docs_md":"new","retained":true}`, old.ID)
		return e
	})
	unlock()
	if e != nil {
		t.Fatal(e)
	}
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	extras := result.row.Extras.(map[string]any)
	agent := extras["agent"].(map[string]any)
	if extras["docs_md"] != "new" || extras["retained"] != true || agent["session_id"] != session || agent["at"] == nil {
		t.Fatal(extras)
	}
}

func TestEnvironmentSecretRenamesSwapChainOverwriteAndRollback(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		keys    []string
		renames map[string]string
		values  map[string]string
		want    map[string]string
	}{
		{
			name:    "swap",
			keys:    []string{"A", "B"},
			renames: map[string]string{"A": "B", "B": "A"},
			want:    map[string]string{"A": "val-b", "B": "val-a"},
		},
		{
			name:    "chain",
			keys:    []string{"B", "C"},
			renames: map[string]string{"A": "B", "B": "C"},
			want:    map[string]string{"B": "val-a", "C": "val-b"},
		},
		{
			name:    "swap_with_override",
			keys:    []string{"A", "B"},
			renames: map[string]string{"A": "B", "B": "A"},
			values:  map[string]string{"A": "new-a"},
			want:    map[string]string{"A": "new-a", "B": "val-a"},
		},
		{
			name:    "overwrite_existing_target",
			keys:    []string{"A", "B"},
			renames: map[string]string{"A": "B"},
			values:  map[string]string{"A": "new-a"},
			want:    map[string]string{"A": "new-a", "B": "val-a"},
		},
		{
			name:    "empty_source_clears_stale_target",
			keys:    []string{"B"},
			renames: map[string]string{"EMPTY": "B"},
			want:    map[string]string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := testRepo(t)
			vault := &memorySecrets{values: map[string]string{}}
			initKeys := []string{"A", "B"}
			env, err := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{
				Name:         "Renames",
				Variables:    map[string]any{"host": "https://fixture.test"},
				SecretKeys:   &initKeys,
				SecretValues: map[string]string{"A": "val-a", "B": "val-b"},
			}, vault)
			if err != nil {
				t.Fatal(err)
			}
			keys := append([]string{}, tc.keys...)
			if _, err = r.SaveEnvironment(ctx, "w1", env.ID, UpsertEnvironment{
				Name:          "Renames",
				Variables:     map[string]any{"host": "https://fixture.test"},
				SecretKeys:    &keys,
				SecretRenames: tc.renames,
				SecretValues:  tc.values,
			}, vault); err != nil {
				t.Fatal(err)
			}
			got := loadBlob(vault, EnvironmentSecretRef(env.ID))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%s: blob=%#v want=%#v", tc.name, got, tc.want)
			}
		})
	}

	// SQL failure on environment PATCH must roll back the mutated SecretStore blob.
	r := testRepo(t)
	vault := &memorySecrets{values: map[string]string{}}
	initKeys := []string{"TOKEN"}
	env, err := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{
		Name:         "Rollback",
		Variables:    map[string]any{"host": "https://fixture.test"},
		SecretKeys:   &initKeys,
		SecretValues: map[string]string{"TOKEN": "keep-original"},
	}, vault)
	if err != nil {
		t.Fatal(err)
	}
	before := vault.values[EnvironmentSecretRef(env.ID)]
	if _, err = r.store.Writer.Exec(`CREATE TRIGGER fail_env_update BEFORE UPDATE ON api_environments WHEN NEW.name='FailEnvSQL' BEGIN SELECT RAISE(ABORT,'synthetic env failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = r.SaveEnvironment(ctx, "w1", env.ID, UpsertEnvironment{
		Name:         "FailEnvSQL",
		Variables:    map[string]any{"host": "https://fixture.test"},
		SecretKeys:   &initKeys,
		SecretValues: map[string]string{"TOKEN": "replaced-value"},
	}, vault); err == nil || vault.values[EnvironmentSecretRef(env.ID)] != before {
		t.Fatalf("failed environment UPDATE did not roll back secret blob: err=%v got=%q want=%q", err, vault.values[EnvironmentSecretRef(env.ID)], before)
	}
}

type failingReadSecrets struct {
	*memorySecrets
	getErr error
	puts   int
}

func (s *failingReadSecrets) Get(k string) (string, bool, error) {
	if s.getErr != nil {
		return "", false, s.getErr
	}
	return s.memorySecrets.Get(k)
}
func (s *failingReadSecrets) Put(k, v string) error {
	s.puts++
	return s.memorySecrets.Put(k, v)
}

func TestSaveSecureRequestCreateFailureCleansOrphanAndAuthOmittedPatchSkipsVault(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	baseVault := &memorySecrets{values: map[string]string{}}
	if _, err := r.store.Writer.Exec(`CREATE TRIGGER fail_api_insert BEFORE INSERT ON api_requests WHEN NEW.name='FailInsert' BEGIN SELECT RAISE(ABORT,'synthetic insert failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{
		Name:   "FailInsert",
		Method: "GET",
		URL:    "https://fixture.test",
		Auth:   map[string]any{"type": "bearer", "token": "must-not-orphan"},
	}, baseVault); err == nil {
		t.Fatal("expected insert trigger failure")
	}
	if len(baseVault.values) != 0 {
		t.Fatalf("failed request create leaked orphaned secret blob(s): %d", len(baseVault.values))
	}

	colA, err := r.SaveCollection(ctx, "w1", "", UpsertCollection{Name: "Folder A"})
	if err != nil {
		t.Fatal(err)
	}
	colB, err := r.SaveCollection(ctx, "w1", "", UpsertCollection{Name: "Folder B"})
	if err != nil {
		t.Fatal(err)
	}
	orig, err := r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{
		CollectionID: &colA.ID,
		Name:         "MoveMe",
		Method:       "GET",
		URL:          "https://fixture.test",
		Auth:         map[string]any{"type": "bearer", "token": "keep-secret"},
	}, baseVault)
	if err != nil {
		t.Fatal(err)
	}
	locked := &failingReadSecrets{memorySecrets: baseVault, getErr: errors.New("keychain locked")}
	moved, err := r.SaveSecureRequest(ctx, "w1", orig.ID, UpsertRequest{
		CollectionID: &colB.ID,
		Name:         "MoveMe",
		Method:       "GET",
		URL:          orig.URL,
	}, locked)
	if err != nil {
		t.Fatalf("auth-omitted move failed while vault locked: %v", err)
	}
	if moved.ID != orig.ID || moved.CollectionID == nil || *moved.CollectionID != colB.ID || locked.puts != 0 {
		t.Fatalf("move lost ID/collection or unexpectedly wrote vault: moved=%+v puts=%d", moved, locked.puts)
	}
	if ref, ok := MarkerRef(moved.Auth.(map[string]any)["token"]); !ok || ref != RequestSecretRef(orig.ID) {
		t.Fatalf("move corrupted $secret marker: %#v", moved.Auth)
	}
}
