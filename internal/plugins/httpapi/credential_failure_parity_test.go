package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"otto/internal/core"
	"otto/internal/plugins/protocol"
	"otto/internal/secrets"
)

type credentialFailureSecrets struct {
	secrets.SecretStore
	err   error
	calls int
}

func (s *credentialFailureSecrets) Get(string) (string, bool, error) {
	s.calls++
	return "", false, s.err
}

func TestPluginHostCredentialFailureBodies(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.manager.Registry().Upsert(ctx, protocol.Record{Slug: "credential-errors", Name: "Credential errors", Source: t.TempDir(), Exec: []string{"never-launched"}, Token: "private-credential-errors", Health: "/health", InstalledAt: "2026-01-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.manager.Registry().SetEnabled(ctx, "credential-errors", true); err != nil {
		t.Fatal(err)
	}
	host := f.handler.(*Handler).o.Host.(*SQLHost)
	for _, tc := range []struct {
		name, provider, account string
		secretErr               error
		wantStatus              int
		wantBody                string
		wantSecretCalls         int
	}{
		{"absent token", "jira", "jira", nil, 404, "token missing", 1},
		{"non Jira account", "linear", "jira", nil, 404, "not a Jira account", 0},
		{"missing account keeps source domain prefix", "jira", "missing-account", nil, 404, "not found: issue account", 0},
		{"secret backend error remains raw", "jira", "jira", errors.New("private secret backend unavailable"), 500, "private secret backend unavailable", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.store.Writer.Exec("UPDATE issue_accounts SET provider=? WHERE id='jira'", tc.provider); err != nil {
				t.Fatal(err)
			}
			store := &credentialFailureSecrets{err: tc.secretErr}
			host.secrets = store
			res := f.request(t, http.MethodGet, "/api/v1/plugin-host/jira/credentials?account="+tc.account, "private-credential-errors", nil)
			body := string(read(t, res))
			if res.StatusCode != tc.wantStatus || body != tc.wantBody {
				t.Errorf("got HTTP %d %q; want HTTP %d %q", res.StatusCode, body, tc.wantStatus, tc.wantBody)
			}
			if got := res.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
				t.Errorf("content type %q", got)
			}
			if store.calls != tc.wantSecretCalls {
				t.Errorf("secret lookups=%d want %d", store.calls, tc.wantSecretCalls)
			}
		})
	}
}

func TestPluginHostOtherDomainFailuresKeepPrefixes(t *testing.T) {
	for _, tc := range []struct {
		kind core.Kind
		want int
		body string
	}{
		{core.NotFound, 404, "not found: unrelated"},
		{core.Invalid, 400, "invalid: unrelated"},
		{core.Internal, 500, "internal: unrelated"},
	} {
		w := httptest.NewRecorder()
		hostError(w, httptest.NewRequest(http.MethodGet, "/", nil), core.Error{Kind: tc.kind, Detail: "unrelated"})
		if w.Code != tc.want || w.Body.String() != tc.body {
			t.Errorf("got %d %q; want %d %q", w.Code, w.Body.String(), tc.want, tc.body)
		}
	}
}
