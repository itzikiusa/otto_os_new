package httpapi

import (
	"context"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/plugins/protocol"
	"strings"
	"testing"
)

func TestSourcePluginCodecHostExtractorsPrecedeEnabledToken(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/api/v1/plugin-host/agents/run", "{", 400},
		{"POST", "/api/v1/plugin-host/agents/run", `{"prompt":false}`, 422},
		{"POST", "/api/v1/plugin-host/agents/run", `{"prompt":"\ud800"}`, 400},
		{"POST", "/api/v1/plugin-host/agents/run", `{"prompt":"valid"}`, 401},
		{"GET", "/api/v1/plugin-host/jira/credentials", "", 400},
		{"HEAD", "/api/v1/plugin-host/jira/credentials", "", 400},
		{"GET", "/api/v1/plugin-host/jira/credentials?account=x&account=y", "", 400},
		{"GET", "/api/v1/plugin-host/jira/credentials?account=x", "", 401},
	} {
		t.Run(tc.method+tc.path+tc.body, func(t *testing.T) {
			var body []byte
			if tc.method == "POST" {
				body = []byte(tc.body)
			}
			r := f.request(t, tc.method, tc.path, "", body)
			if r.StatusCode != tc.want {
				t.Fatalf("source extractor before token: got%d want%d body=%s", r.StatusCode, tc.want, read(t, r))
			}
			if tc.method == "HEAD" && len(read(t, r)) != 0 {
				t.Fatal("HEAD emitted a body")
			}
		})
	}
	r := f.request(t, "POST", "/api/v1/plugin-host/agents/run", "", nil)
	if r.StatusCode != 415 {
		t.Fatal("source Json content-type rejection must precede token", r.StatusCode)
	}
	r = f.request(t, "POST", "/api/v1/plugin-host/agents/run", "", []byte(`{"prompt":"`+strings.Repeat("x", httpjson.DefaultBodyLimit)+`"}`))
	if r.StatusCode != 413 {
		t.Fatal("source two-MiB Json limit must precede token", r.StatusCode)
	}
}
func TestSourcePluginCodecAccountQueryAndOptionalTuple(t *testing.T) {
	f := newFixture(t)
	_, e := f.manager.Registry().Upsert(context.Background(), protocol.Record{Slug: "codec", Name: "Codec", Source: t.TempDir(), Exec: []string{"never-launched"}, Token: "private-codec-token", Health: "/health", InstalledAt: "2026-01-01T00:00:00Z"})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.manager.Registry().SetEnabled(context.Background(), "codec", true); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"account=jira&future=%GG;ignored", 200},
		{"account=jira%GG", 404}, {"account=jira;other=x", 404}, {"account=%FF", 404},
		{"account=", 404}, {"Account=jira", 400}, {"account=jira&account=jira", 400},
	} {
		r := f.request(t, "GET", "/api/v1/plugin-host/jira/credentials?"+tc.query, "private-codec-token", nil)
		if r.StatusCode != tc.want {
			t.Errorf("source query %s: got%d want%d", tc.query, r.StatusCode, tc.want)
		}
	}
	for _, body := range []string{`["prompt",null,null,"unsupported"]`, `{"prompt":"p","provider":"unsupported","future":"\ud800"}`} {
		r := f.request(t, http.MethodPost, "/api/v1/plugin-host/agents/run", "private-codec-token", []byte(body))
		if r.StatusCode != 400 || !strings.Contains(string(read(t, r)), "no headless runner") {
			t.Fatal("typed request failed before real unsupported-provider dispatch", r.StatusCode)
		}
	}
}

func TestSourcePluginCodecHTTPDefaultPositionalSlots(t *testing.T) {
	f := newFixture(t)
	_, e := f.manager.Registry().Upsert(context.Background(), protocol.Record{Slug: "tuple", Name: "Tuple", Source: t.TempDir(), Exec: []string{"never-launched"}, Token: "private-tuple-token", Health: "/health", InstalledAt: "2026-01-01T00:00:00Z"})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.manager.Registry().SetEnabled(context.Background(), "tuple", true); e != nil {
		t.Fatal(e)
	}
	r := f.request(t, "POST", "/api/v1/plugin-host/agents/run", "private-tuple-token", []byte(`["full prompt"]`))
	// This selected private SQLHost has no AgentRunner. Reaching that genuine
	// operational failure proves default slots decoded, without a fake reply/CLI.
	if r.StatusCode != 500 || !strings.Contains(string(read(t, r)), "headless agent runtime is unavailable") {
		t.Fatal("source default Option tuple rejected before host execution", r.StatusCode)
	}
}
