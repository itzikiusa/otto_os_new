package connectionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"testing"
)

type nativeDBNoReadSecrets struct{ reads int }

func (s *nativeDBNoReadSecrets) Get(string) (string, bool, error) {
	s.reads++
	panic("native DB handler read secret before actual shared DB resolver")
}
func (*nativeDBNoReadSecrets) Put(string, string) error { return nil }
func (*nativeDBNoReadSecrets) Delete(string) error      { return nil }
func TestNativeDBTestBypassesCLIAndSecretPrefetchAfterSourcePolicy(t *testing.T) {
	f := setup(t)
	backend := &nativeDBNoReadSecrets{}
	native, cli := 0, 0
	h, err := New(Options{Repo: f.repo, Secrets: backend, Policy: f.p, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Validate: func(connectionsrepo.ConnectionKind, json.RawMessage, bool) error { return nil }, NativeDBTest: func(_ context.Context, a auth.Context, c connectionsrepo.Connection) (TestResponse, error) {
		native++
		if a.EffectiveUser.ID != "root" || c.ID == "" {
			t.Fatal("lost identity")
		}
		return TestResponse{OK: true, Message: "native"}, nil
	}, Test: func(context.Context, auth.Context, connectionsrepo.Connection, *string) (TestResponse, error) {
		cli++
		return TestResponse{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	f.h = h
	for _, kind := range []connectionsrepo.ConnectionKind{connectionsrepo.Mysql, connectionsrepo.Postgres, connectionsrepo.Redis, connectionsrepo.Mongodb, connectionsrepo.Clickhouse} {
		ref := "opaque-unread"
		ws := "w"
		c, err := f.repo.Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: &ws, Name: "private", Kind: kind, Params: json.RawMessage(`{"host":"private.fixture.invalid"}`), CreatedBy: "root", SecretRef: &ref})
		if err != nil {
			t.Fatal(err)
		}
		w := req(t, f, "POST", "/connections/"+c.ID+"/test", "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		f.p.deny["resource:configure"] = true
		before := native
		w = req(t, f, "POST", "/connections/"+c.ID+"/test", "")
		if w.Code != 403 || native != before {
			t.Fatal("native call before configure guard", w.Code, native)
		}
		delete(f.p.deny, "resource:configure")
	}
	if native != 5 || cli != 0 || backend.reads != 0 {
		t.Fatal(native, cli, backend.reads)
	}
}
