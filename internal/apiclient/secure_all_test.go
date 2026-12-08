package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/secrets"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func secureAllLegacy(t *testing.T, r *Repository, name string, auth any) Request {
	t.Helper()
	q, e := r.SaveRequest(context.Background(), "w1", "", UpsertRequest{Name: name, Method: "GET", URL: "https://api.test/x", Headers: []any{}, Query: []any{}, BodyMode: "none", Auth: auth})
	if e != nil {
		t.Fatal(e)
	}
	return q
}
func TestSourceSecureAllSweepsAndIsIdempotent(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	s := secrets.NewFileStore(t.TempDir())
	q := secureAllLegacy(t, r, "legacy", map[string]any{"type": "bearer", "token": "tk-1"})
	env, e := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{Name: "prod", Variables: map[string]any{"base": "https://x", "api_token": "sekret"}}, s)
	if e != nil {
		t.Fatal(e)
	}
	counts, e := r.SecureAll(ctx, "w1", s)
	if e != nil || counts.RequestsSecured != 1 || counts.EnvironmentKeysSecured != 1 {
		t.Fatal(counts, e)
	}
	after, e := r.GetRequest(ctx, "w1", q.ID)
	if e != nil {
		t.Fatal(e)
	}
	own := RequestSecretRef(q.ID)
	if ref, ok := MarkerRef(after.Auth.(map[string]any)["token"]); !ok || ref != own {
		t.Fatal(after.Auth)
	}
	raw, ok, e := s.Get(own)
	if e != nil || !ok || !strings.Contains(raw, "tk-1") {
		t.Fatal("blob missing", e)
	}
	if strings.Contains(jsonText(after.Auth), "tk-1") {
		t.Fatal("plaintext row")
	}
	ea, e := r.GetEnvironment(ctx, "w1", env.ID)
	if e != nil || !reflect.DeepEqual(ea.SecretKeys, []string{"api_token"}) {
		t.Fatal(ea, e)
	}
	if v := ea.Variables.(map[string]any); v["api_token"] != nil || v["base"] != "https://x" {
		t.Fatal(v)
	}
	raw, ok, e = s.Get(EnvironmentSecretRef(env.ID))
	if e != nil || !ok || !strings.Contains(raw, "sekret") {
		t.Fatal("env blob missing", e)
	}
	counts, e = r.SecureAll(ctx, "w1", s)
	if e != nil || counts != (SecuredCounts{}) {
		t.Fatal(counts, e)
	}
	if strings.Contains(jsonText(CollectionToOpenAPI(Collection{ID: "c", Name: "col"}, []Request{after})), "tk-1") {
		t.Fatal("export plaintext")
	}
}
func TestSourceSecureAllOwnAuthForeignWorkspaceAndHistory(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	s := secrets.NewFileStore(t.TempDir())
	q := secureAllLegacy(t, r, "mine", map[string]any{"type": "bearer", "token": "live-tok"})
	if _, e := r.SecureAll(ctx, "w1", s); e != nil {
		t.Fatal(e)
	}
	stored, e := r.GetRequest(ctx, "w1", q.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	exec, e := NewExecutor(r, s, bus)
	if e != nil {
		t.Fatal(e)
	}
	defer exec.Close()
	resolved, _, e := exec.resolveAuth(ctx, "w1", stored.Auth)
	if e != nil || resolved.(map[string]any)["token"] != "live-tok" {
		t.Fatal(resolved, e)
	}
	after, e := r.GetRequest(ctx, "w1", q.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := MarkerRef(after.Auth.(map[string]any)["token"]); !ok {
		t.Fatal("execution mutated row")
	}
	if _, _, e = exec.resolveAuth(ctx, "w2", stored.Auth); e == nil || !strings.Contains(e.Error(), "outside this workspace") {
		t.Fatal(e)
	}
	if RedactAuth(stored.Auth).(map[string]any)["token"] != "***" {
		t.Fatal("history marker unredacted")
	}
	snapshot := savedSnapshot(stored, ExecuteRequest{Method: "GET", URL: stored.URL, Auth: resolved}, RunSavedRequestReq{}, nil)
	if snapshot["auth"].(map[string]any)["token"] != "***" {
		t.Fatal("actual history snapshot contains resolved secret")
	}
	req := ExecuteRequest{URL: "https://new-host.test/x", Auth: stored.Auth}
	if e = exec.authorizeSecrets(ctx, "w1", Actor{UserID: "private", Agent: true}, req, map[string]any{}, map[string]any{}, nil, nil); e == nil {
		t.Fatal("migration bypassed source host binding")
	}
	req.URL = q.URL
	if e = exec.authorizeSecrets(ctx, "w1", Actor{UserID: "private", Agent: true}, req, map[string]any{}, map[string]any{}, nil, nil); e != nil {
		t.Fatal(e)
	}
}

type secureAllFaults struct {
	secrets.SecretStore
	getErr, putErr error
	getHook        func(string)
}

func (s *secureAllFaults) Get(k string) (string, bool, error) {
	if s.getHook != nil {
		s.getHook(k)
	}
	if s.getErr != nil {
		return "", false, s.getErr
	}
	return s.SecretStore.Get(k)
}
func (s *secureAllFaults) Put(k, v string) error {
	if s.putErr != nil {
		return s.putErr
	}
	return s.SecretStore.Put(k, v)
}
func TestSecureAllCheckedRequestReadsAndSourcePartialFailure(t *testing.T) {
	for _, bad := range []string{"unavailable", "not-json", `{"token":42}`} {
		t.Run(bad, func(t *testing.T) {
			r := testRepo(t)
			ctx := context.Background()
			s := secrets.NewFileStore(t.TempDir())
			q := secureAllLegacy(t, r, "legacy", map[string]any{"type": "bearer", "token": "unchanged-private"})
			f := &secureAllFaults{SecretStore: s}
			if bad == "unavailable" {
				f.getErr = errors.New("private-unavailable-detail")
			} else if e := s.Put(RequestSecretRef(q.ID), bad); e != nil {
				t.Fatal(e)
			}
			if _, e := r.SecureAll(ctx, "w1", f); e == nil || strings.Contains(e.Error(), "private-unavailable-detail") || strings.Contains(e.Error(), "42") {
				t.Fatal(e)
			}
			after, e := r.GetRequest(ctx, "w1", q.ID)
			if e != nil || after.Auth.(map[string]any)["token"] != "unchanged-private" {
				t.Fatal(after, e)
			}
		})
	}
	r := testRepo(t)
	ctx := context.Background()
	s := secrets.NewFileStore(t.TempDir())
	first := secureAllLegacy(t, r, "first", map[string]any{"type": "bearer", "token": "first-private"})
	second := secureAllLegacy(t, r, "second", map[string]any{"type": "bearer", "token": "second-private"})
	if _, e := r.store.Writer.ExecContext(ctx, `CREATE TRIGGER secure_all_fail BEFORE UPDATE OF auth_json ON api_requests WHEN OLD.id='`+second.ID+`' BEGIN SELECT RAISE(ABORT,'private write failed'); END`); e != nil {
		t.Fatal(e)
	}
	if _, e := r.SecureAll(ctx, "w1", s); e == nil {
		t.Fatal("SQL failure ignored")
	}
	a, _ := r.GetRequest(ctx, "w1", first.ID)
	b, _ := r.GetRequest(ctx, "w1", second.ID)
	if _, ok := MarkerRef(a.Auth.(map[string]any)["token"]); !ok || b.Auth.(map[string]any)["token"] != "second-private" {
		t.Fatal("per-row source commit changed")
	}
	blob, ok, e := s.Get(RequestSecretRef(second.ID))
	if e != nil || !ok || !strings.Contains(blob, "second-private") {
		t.Fatal("source pre-SQL secret commit was rolled back", e)
	}
}
func TestSecureAllForeignDanglingMarkersAndEnvironmentPredicates(t *testing.T) {
	for _, name := range []string{"API_TOKEN", "clientSecret", "db_password", "x-api-key", "Authorization"} {
		if !secureAllSecretShaped(name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"base_url", "region", "user", "api_toKen"} {
		if secureAllSecretShaped(name) {
			t.Fatal(name)
		}
	}
	r := testRepo(t)
	ctx := context.Background()
	s := secrets.NewFileStore(t.TempDir())
	q := secureAllLegacy(t, r, "foreign", map[string]any{"type": "bearer", "token": map[string]any{"$secret": RequestSecretRef("foreign")}})
	if _, e := r.SecureAll(ctx, "w1", s); e == nil {
		t.Fatal("foreign marker accepted")
	} else {
		status, _ := core.AsProblem(e)
		if status != 500 {
			t.Fatal("source foreign marker error must be internal", e)
		}
	}
	if _, e := r.store.Writer.ExecContext(ctx, `UPDATE api_requests SET auth_json=? WHERE id=?`, jsonText(map[string]any{"type": "bearer", "token": map[string]any{"$secret": RequestSecretRef(q.ID)}}), q.ID); e != nil {
		t.Fatal(e)
	}
	counts, e := r.SecureAll(ctx, "w1", s)
	if e != nil || counts.RequestsSecured != 1 {
		t.Fatal(counts, e)
	}
	a, e := r.GetRequest(ctx, "w1", q.ID)
	if e != nil || a.Auth.(map[string]any)["token"] != "" {
		t.Fatal(a, e)
	}
	env, e := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{Name: "raw name", Variables: map[string]any{"base": "https://x", "z_token": "z", "A_secret": "a", "password_empty": "", "token_num": json.Number("42"), "api_toKen": "keep"}}, s)
	if e != nil {
		t.Fatal(e)
	}
	faults := &secureAllFaults{SecretStore: s, getErr: errors.New("source env read ignored")}
	counts, e = r.SecureAll(ctx, "w1", faults)
	if e == nil {
		t.Fatal("strict request read must still fail first")
	}
	if e = r.DeleteRequest(ctx, "w1", q.ID, s); e != nil {
		t.Fatal(e)
	}
	counts, e = r.SecureAll(ctx, "w1", faults)
	if e != nil || counts.EnvironmentKeysSecured != 2 {
		t.Fatal(counts, e)
	}
	v, e := r.GetEnvironment(ctx, "w1", env.ID)
	if e != nil || !reflect.DeepEqual(v.SecretKeys, []string{"A_secret", "z_token"}) {
		t.Fatal(v, e)
	}
	vars := v.Variables.(map[string]any)
	if vars["base"] != "https://x" || vars["api_toKen"] != "keep" || vars["password_empty"] != "" || vars["token_num"] != json.Number("42") {
		t.Fatal(vars)
	}
	if _, ok := vars["A_secret"]; ok {
		t.Fatal("secret variable not stripped")
	}
}
func TestSecureAllSharesSaveGuardAndCancellationWaitsForOwnedIO(t *testing.T) {
	r := testRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base := secrets.NewFileStore(t.TempDir())
	q := secureAllLegacy(t, r, "race", map[string]any{"type": "bearer", "token": "old-private"})
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f := &secureAllFaults{SecretStore: base, getHook: func(k string) {
		if k == RequestSecretRef(q.ID) {
			once.Do(func() { close(entered); <-release })
		}
	}}
	done := make(chan error, 1)
	go func() { _, e := r.SecureAll(ctx, "w1", f); done <- e }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("did not enter secret IO")
	}
	cancel()
	select {
	case <-done:
		t.Fatal("owned secret callback detached")
	default:
	}
	close(release)
	if e := <-done; e == nil {
		t.Fatal("cancelled sweep kept writing")
	}
	a, e := r.GetRequest(context.Background(), "w1", q.ID)
	if e != nil || a.Auth.(map[string]any)["token"] != "old-private" {
		t.Fatal(a, e)
	}
	if _, ok, e := base.Get(RequestSecretRef(q.ID)); e != nil || ok {
		t.Fatal("secret written after cancellation", e)
	}
	entered2, release2 := make(chan struct{}), make(chan struct{})
	var once2 sync.Once
	f2 := &secureAllFaults{SecretStore: base, getHook: func(k string) {
		if k == RequestSecretRef(q.ID) {
			once2.Do(func() { close(entered2); <-release2 })
		}
	}}
	swept := make(chan error, 1)
	go func() { _, e := r.SecureAll(context.Background(), "w1", f2); swept <- e }()
	<-entered2
	edit := make(chan error, 1)
	go func() {
		_, e := r.SaveSecureRequest(context.Background(), "w1", q.ID, UpsertRequest{Name: "new", Method: "GET", URL: q.URL, Auth: map[string]any{"type": "bearer", "token": "new-private"}}, base)
		edit <- e
	}()
	deadline := time.Now().Add(time.Second)
	for {
		requestGuardsMu.Lock()
		value, ok := requestGuards.Load(q.ID)
		queued := ok && value.(*requestGuardEntry).references >= 2
		requestGuardsMu.Unlock()
		if queued {
			break
		}
		if time.Now().After(deadline) {
			close(release2)
			<-swept
			<-edit
			t.Fatal("actual Save never entered shared credential guard")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case e := <-edit:
		t.Fatal("Save bypassed shared request guard", e)
	default:
	}
	close(release2)
	if e := <-swept; e != nil {
		t.Fatal(e)
	}
	if e := <-edit; e != nil {
		t.Fatal(e)
	}
	blob := loadBlob(base, RequestSecretRef(q.ID))
	if blob["token"] != "new-private" {
		t.Fatal("later edit overwritten")
	}
}
