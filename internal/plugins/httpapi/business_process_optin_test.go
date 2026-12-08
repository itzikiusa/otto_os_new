package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/gitcmd"
	"otto/internal/plugins/protocol"
)

func pluginBusinessPrivateHome(t *testing.T) {
	t.Helper()
	if os.Getenv("OTTO_PLUGIN_TEST_BUSINESS_PARITY") != "1" {
		t.Skip("root-owned actual plugin business/process fixture; not counted as executed")
	}
	home := t.TempDir()
	for name, value := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"), "CLAUDE_CONFIG_DIR": filepath.Join(home, "claude"), "CODEX_HOME": filepath.Join(home, "codex"), "OTTO_API_TOKEN": "", "OTTO_TP_DAEMON_TOKEN": "", "OTTO_TP_AUTOSCAN_MS": "", "OTTO_TP_STUCK_MS": "", "GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1"} {
		t.Setenv(name, value)
	}
}
func pluginBusinessBinary(t *testing.T, key string) string {
	t.Helper()
	p := os.Getenv(key)
	info, e := os.Stat(p)
	if !filepath.IsAbs(p) || e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		t.Fatalf("%s must name an explicit existing finished executable", key)
	}
	return p
}
func pluginBusinessInstall(t *testing.T, f *fixture, slug string, argv []string) protocol.Record {
	t.Helper()
	p, e := f.manager.Install(context.Background(), filepath.Join("..", "..", "..", "examples", "plugins", slug))
	if e != nil {
		t.Fatal(e)
	}
	p.Exec = argv
	p, e = f.manager.Registry().Upsert(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.manager.Enable(context.Background(), slug); e != nil {
		t.Fatal(e)
	}
	return p
}
func pluginBusinessJSON(t *testing.T, f *fixture, slug, method, path string, body any, status int) map[string]any {
	t.Helper()
	var data []byte
	var e error
	if body != nil {
		data, e = json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
	}
	response := f.request(t, method, "/api/v1/plugins/"+slug+path, f.rootToken, data)
	raw := read(t, response)
	if response.StatusCode != status {
		t.Fatalf("%s %s status%d want%d: %s", method, path, response.StatusCode, status, raw)
	}
	if status != 200 {
		return nil
	}
	var out map[string]any
	if e = json.Unmarshal(raw, &out); e != nil {
		t.Fatal(e, string(raw))
	}
	return out
}

// Replays the source scripted DORA fixture's actual branch/tag timeline through
// the real supervisor+SQLHost+proxy instead of a mocked /repos callback.
func TestPluginBusinessRustDORAAllFourMetricsAndRetainedConfig(t *testing.T) {
	pluginBusinessPrivateHome(t)
	binary := pluginBusinessBinary(t, "OTTO_DORA_PLUGIN_BIN")
	f := newFixture(t)
	repo := t.TempDir()
	now := time.Now().UTC().Unix()
	const day = int64(86400)
	git := func(days int64, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := gitcmd.HardenedCommand(ctx, append([]string{"-C", repo, "-c", "user.name=Private", "-c", "user.email=private@example.test", "-c", "commit.gpgsign=false"}, args...)...)
		stamp := fmt.Sprintf("@%d +0000", now-days*day)
		cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("owned fixture git %q: %v %s", args, e, out)
		}
	}
	write := func(value string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(repo, "a.txt"), []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	git(27, "init", "-q", "-b", "develop")
	write("0")
	git(27, "add", ".")
	git(27, "commit", "-q", "-m", "init")
	git(25, "checkout", "-q", "-b", "feature/one")
	write("1")
	git(25, "commit", "-aqm", "PROJ-1 add thing")
	git(24, "checkout", "-q", "develop")
	git(24, "merge", "-q", "--no-ff", "-m", "Merge branch 'feature/one'", "feature/one")
	write("2")
	git(20, "commit", "-aqm", "chore: release v1")
	git(20, "tag", "v1-deployed")
	git(19, "checkout", "-q", "-b", "hotfix/fix")
	write("3")
	git(19, "commit", "-aqm", "PROJ-2 urgent fix")
	git(18, "checkout", "-q", "develop")
	git(18, "merge", "-q", "--no-ff", "-m", "Merge branch 'hotfix/fix'", "hotfix/fix")
	write("4")
	git(16, "commit", "-aqm", "chore: release v2")
	git(16, "tag", "v2-deployed")
	if _, e := f.store.Writer.Exec("UPDATE repos SET name='fix',path=? WHERE id='repo'", repo); e != nil {
		t.Fatal(e)
	}
	p := pluginBusinessInstall(t, f, "dora-metrics", []string{binary})
	for _, selector := range []string{"repo", "fix", "all"} {
		m := pluginBusinessJSON(t, f, p.Slug, "GET", "/metrics?repo="+selector+"&days=28", nil, 200)
		for key, want := range map[string]float64{"df_per_week": 0.5, "lead_median_h": 72, "cfr": 0.5, "mttr_h": 96, "unrecovered": 0} {
			got, ok := m[key].(float64)
			if !ok || math.Abs(got-want) > 1e-6 {
				t.Fatalf("source all-four metric %s=%v want%v", key, m[key], want)
			}
		}
		counts := m["counts"].(map[string]any)
		for key, want := range map[string]float64{"feature": 1, "hotfix": 1, "release": 0} {
			if counts[key] != want {
				t.Fatal("source merge counts", counts)
			}
		}
		tiers := m["tiers"].(map[string]any)
		if tiers["cfr"] != "low" || tiers["overall"] != "low" {
			t.Fatal("source tiers", tiers)
		}
		var deploys, hotfix float64
		for _, w := range m["weekly"].([]any) {
			row := w.(map[string]any)
			deploys += row["deploys"].(float64)
			hotfix += row["hotfix"].(float64)
		}
		if deploys != 2 || hotfix != 1 {
			t.Fatal("source weekly totals", deploys, hotfix)
		}
		critical := false
		for _, s := range m["suggestions"].([]any) {
			if s.(map[string]any)["severity"] == "critical" {
				critical = true
			}
		}
		if !critical {
			t.Fatal("source critical suggestion missing")
		}
	}
	pluginBusinessJSON(t, f, p.Slug, "GET", "/metrics?repo=missing&days=28", nil, 404)
	for _, body := range []any{map[string]any{"deploy_tag_pattern": ""}, map[string]any{"scan_depth": 1}} {
		pluginBusinessJSON(t, f, p.Slug, "PUT", "/config", body, 400)
	}
	cfg := pluginBusinessJSON(t, f, p.Slug, "PUT", "/config", map[string]any{"deploy_tag_pattern": "prod-"}, 200)
	if cfg["scan_depth"] != float64(5000) {
		t.Fatal("source defaults", cfg)
	}
	if e := f.manager.Disable(context.Background(), p.Slug); e != nil {
		t.Fatal(e)
	}
	if _, e := f.manager.Enable(context.Background(), p.Slug); e != nil {
		t.Fatal(e)
	}
	cfg = pluginBusinessJSON(t, f, p.Slug, "GET", "/config", nil, 200)
	if cfg["deploy_tag_pattern"] != "prod-" {
		t.Fatal("plugin data lost on restart", cfg)
	}
	changed := pluginBusinessJSON(t, f, p.Slug, "GET", "/metrics?repo=repo&days=28", nil, 200)
	if len(changed["deployments"].([]any)) != 0 {
		t.Fatal("source config must change actual metric", changed["deployments"])
	}
}

// Actual unchanged Node business routes persist via its own source file store.
// Private Jira is reached only through real SQLHost account+SecretStore lookup.
func TestPluginBusinessNodeJiraCredentialsPeopleGoalsAndRetainedConfig(t *testing.T) {
	pluginBusinessPrivateHome(t)
	node := pluginBusinessBinary(t, "OTTO_NODE_PLUGIN_BIN")
	f := newFixture(t)
	var jiraCalls atomic.Int32
	jira := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jiraCalls.Add(1)
		user, token, ok := r.BasicAuth()
		if !ok || user != "fixture@example.test" || token != "test-jira-secret" {
			t.Error("actual private SQLHost credentials not used")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path != "/rest/api/3/project/search" {
			t.Error("unexpected private Jira route", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"values":[{"key":"TP","name":"Team Performance Fixture"}],"isLast":true}`)
	}))
	defer jira.Close()
	if _, e := f.store.Writer.Exec("UPDATE issue_accounts SET api_base_url=? WHERE id='jira'", jira.URL); e != nil {
		t.Fatal(e)
	}
	p := pluginBusinessInstall(t, f, "team-performance", []string{node, "server.js"})
	response := f.request(t, "GET", "/api/v1/plugins/team-performance/projects?account=jira", f.rootToken, nil)
	raw := read(t, response)
	if response.StatusCode != 200 || !strings.Contains(string(raw), `"key":"TP"`) || !strings.Contains(string(raw), `"scanned":false`) || jiraCalls.Load() == 0 {
		t.Fatal("actual Node→Go host→private Jira", response.StatusCode, string(raw), jiraCalls.Load())
	}
	cfg := pluginBusinessJSON(t, f, p.Slug, "PUT", "/config", map[string]any{"pace_ms": 0, "estimate_rubric": []string{"Private rubric"}}, 200)
	if items, ok := cfg["estimate_rubric"].([]any); !ok || len(items) != 1 || items[0] != "Private rubric" {
		t.Fatal(cfg)
	}
	people := pluginBusinessJSON(t, f, p.Slug, "PUT", "/people", map[string]any{"people": map[string]any{"private-person": map[string]any{"name": " Private Name ", "role": " Developer ", "aliases": []string{" private@example.test "}, "time_off": []any{map[string]any{"from": "2026-06-01", "to": "2026-06-02"}}}}}, 200)
	person := people["people"].(map[string]any)["private-person"].(map[string]any)
	if person["name"] != "Private Name" || person["role"] != "Developer" {
		t.Fatal("source people normalization", person)
	}
	scope := pluginBusinessJSON(t, f, p.Slug, "PUT", "/goals/scope", map[string]any{"account": "jira", "team": []any{map[string]any{"metric": "median_cycle_days", "target": 3}}, "roles": map[string]any{}}, 200)
	if len(scope["team"].([]any)) != 1 {
		t.Fatal("source scope goals", scope)
	}
	over := pluginBusinessJSON(t, f, p.Slug, "PUT", "/override", map[string]any{"account": "jira", "project": "TP", "key": "TP-1", "manual_days": 2, "est_days": 3, "est_reason": "Private correction"}, 200)
	if over["manual_days"] != float64(2) || over["est_days"] != float64(3) {
		t.Fatal("source correction", over)
	}
	pluginBusinessJSON(t, f, p.Slug, "PUT", "/override", map[string]any{"account": "jira", "project": "TP", "key": "TP-1", "manual_days": 0}, 400)
	if e := f.manager.Disable(context.Background(), p.Slug); e != nil {
		t.Fatal(e)
	}
	if _, e := f.manager.Enable(context.Background(), p.Slug); e != nil {
		t.Fatal(e)
	}
	cfg = pluginBusinessJSON(t, f, p.Slug, "GET", "/config", nil, 200)
	if items, ok := cfg["estimate_rubric"].([]any); !ok || len(items) != 1 || items[0] != "Private rubric" {
		t.Fatal("Node config lost on restart")
	}
	scope = pluginBusinessJSON(t, f, p.Slug, "GET", "/goals/scope?account=jira", nil, 200)
	if len(scope["team"].([]any)) != 1 {
		t.Fatal("Node goals lost on restart")
	}
	people = pluginBusinessJSON(t, f, p.Slug, "GET", "/people", nil, 200)
	if people["people"].(map[string]any)["private-person"].(map[string]any)["name"] != "Private Name" {
		t.Fatal("Node people lost on restart")
	}
}

func TestPluginBusinessGoABIGrantsRetainedStateAndTokenRevocation(t *testing.T) {
	pluginBusinessPrivateHome(t)
	binary := pluginBusinessBinary(t, "OTTO_GO_PLUGIN_BIN")
	f := newFixture(t)
	p := pluginBusinessInstall(t, f, "go-compat-fixture", []string{binary})
	identity := pluginBusinessJSON(t, f, p.Slug, "GET", "/identity", nil, 200)
	if identity["slug"] != p.Slug || identity["user"] != f.root || identity["name"] != "Root" {
		t.Fatal("actual forwarded identity", identity)
	}
	response := f.request(t, "GET", "/api/v1/plugins/"+p.Slug+"/host/repos", f.rootToken, nil)
	if response.StatusCode != 200 || !strings.Contains(string(read(t, response)), "Fixture repo") {
		t.Fatal("Go actual host callback")
	}
	response = f.request(t, "GET", "/api/v1/plugins/"+p.Slug+"/identity", f.memberToken, nil)
	if response.StatusCode != 403 {
		t.Fatal("missing plugin grant", response.StatusCode)
	}
	if e := f.grants.SetPluginGrants(context.Background(), f.member, []access.PluginGrant{{Plugin: p.Slug, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	response = f.request(t, "GET", "/api/v1/plugins/"+p.Slug+"/identity", f.memberToken, nil)
	if response.StatusCode != 200 {
		t.Fatal("actual plugin view grant", response.StatusCode)
	}
	pluginBusinessJSON(t, f, p.Slug, "PUT", "/state", map[string]any{"persisted": "source ABI"}, 200)
	if e := f.manager.Disable(context.Background(), p.Slug); e != nil {
		t.Fatal(e)
	}
	response = f.request(t, "GET", "/api/v1/plugin-host/repos", p.Token, nil)
	if response.StatusCode != 401 {
		t.Fatal("disabled plugin token remained authorized", response.StatusCode)
	}
	if _, e := f.manager.Enable(context.Background(), p.Slug); e != nil {
		t.Fatal(e)
	}
	state := pluginBusinessJSON(t, f, p.Slug, "GET", "/state", nil, 200)
	if state["persisted"] != "source ABI" {
		t.Fatal("Go state lost on restart", state)
	}
	response = f.request(t, "GET", "/plugins/"+p.Slug+"/ui/", "", nil)
	if response.StatusCode != 200 || response.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(string(read(t, response)), "otto:init") {
		t.Fatal("actual public Go iframe bytes", response.StatusCode)
	}
}
