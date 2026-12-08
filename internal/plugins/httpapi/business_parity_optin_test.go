package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/gitcmd"
	"otto/internal/plugins/protocol"
	"otto/internal/settings"
)

// Register AFTER all native fixture directories and BEFORE any plugin starts.
// This cleanup stack cannot return and let older TempDir cleanups/test-main exit
// abandon an unknown original owner. Root executes these opt-ins with -timeout=0.
func retainPluginBusinessFixture(t *testing.T, f *fixture) {
	t.Helper()
	t.Cleanup(func() {
		join := func(label string, closeOwner func(context.Context) error) {
			reported := false
			for {
				waiter, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err := closeOwner(waiter)
				cancel()
				if err == nil {
					return
				}
				if !reported {
					t.Errorf("retaining original %s owner until Close proof: %v", label, err)
					reported = true
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		join("plugin HTTP/Codex", f.handler.(*Handler).Close)
		join("plugin supervisor", f.manager.CloseContext)
	})
}
func pluginBusinessDataRoot(t *testing.T, f *fixture) string {
	t.Helper()
	var root string
	if err := f.store.Reader.QueryRow("SELECT root_path FROM workspaces WHERE id='ws'").Scan(&root); err != nil {
		t.Fatal(err)
	}
	return root
}

// Drive the real human/root HTTP reinstall path, then select only the existing
// finished executable in this ISOLATED registry before actual enable. Original
// package manifests/source and user installed plugins are never edited.
func pluginBusinessReinstallHTTP(t *testing.T, f *fixture, slug string, argv []string) protocol.Record {
	t.Helper()
	ctx := context.Background()
	old, err := f.manager.Registry().Get(ctx, slug)
	if err != nil || old == nil {
		t.Fatal("missing original private installation", err)
	}
	source, err := filepath.Abs(filepath.Join("..", "..", "..", "examples", "plugins", slug))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"source": source})
	response := f.request(t, "POST", "/api/v1/plugin-admin/install", f.rootToken, raw)
	body := read(t, response)
	if response.StatusCode != 200 {
		t.Fatalf("actual HTTP reinstall status%d: %s", response.StatusCode, body)
	}
	updated, err := f.manager.Registry().Get(ctx, slug)
	if err != nil || updated == nil || updated.Enabled || updated.Token == old.Token || updated.Token == "" || updated.InstalledAt != old.InstalledAt {
		t.Fatal("source reinstall disable/token/time behavior lost", err)
	}
	if _, running := f.manager.Port(slug); running {
		t.Fatal("replacement retained old published process")
	}
	manifestRaw, err := os.ReadFile(filepath.Join(source, "otto-plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Exec []string `json:"exec"`
	}
	if err = json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(updated.Exec, manifest.Exec) {
		t.Fatal("reinstall did not restore actual source manifest argv")
	}
	for _, token := range []string{old.Token, updated.Token} {
		response = f.request(t, "GET", "/api/v1/plugin-host/repos", token, nil)
		if response.StatusCode != 401 {
			t.Fatal("disabled replacement authorized a plugin token", response.StatusCode)
		}
		_ = read(t, response)
	}
	response = f.request(t, "GET", "/plugins/"+slug+"/ui/", "", nil)
	if response.StatusCode != 404 {
		t.Fatal("disabled replacement still served iframe", response.StatusCode)
	}
	_ = read(t, response)
	updated.Exec = append([]string{}, argv...)
	record, err := f.manager.Registry().Upsert(ctx, *updated)
	if err != nil {
		t.Fatal(err)
	}
	response = f.request(t, "POST", "/api/v1/plugin-admin/"+slug+"/enable", f.rootToken, nil)
	if response.StatusCode != 200 {
		t.Fatal("actual replacement enable failed", response.StatusCode, string(read(t, response)))
	}
	_ = read(t, response)
	for _, check := range []struct {
		token  string
		status int
	}{{old.Token, 401}, {record.Token, 200}} {
		response = f.request(t, "GET", "/api/v1/plugin-host/repos", check.token, nil)
		if response.StatusCode != check.status {
			t.Fatal("source replacement token generation wrong", response.StatusCode, check.status)
		}
		_ = read(t, response)
	}
	return record
}

// A current-time fixture keeps the real 365-day metric window meaningful in
// future CI years without changing the original fixed-June Node fixtures.
func pluginBusinessCurrentDORARepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	stamp := time.Now().UTC().Format(time.RFC3339)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "private current deployment"}, {"tag", "private-DEPLOYED"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		command := gitcmd.HardenedCommand(ctx, append([]string{"-C", repo, "-c", "user.name=Private", "-c", "user.email=private@example.test", "-c", "commit.gpgsign=false"}, args...)...)
		gitcmd.TestHermetic(command)
		command.Env = append(command.Environ(), "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
		output, err := command.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatal("private current deployment fixture", err, string(output))
		}
	}
	return repo
}
func pluginBusinessSameDORAMetrics(t *testing.T, actual, baseline map[string]any) {
	t.Helper()
	for key, want := range baseline {
		// Crossing a UTC Monday can legitimately add/reposition an empty bucket.
		// All stable fields remain exact, and the actual weekly deploy total is real.
		if key == "weekly" {
			continue
		}
		if !reflect.DeepEqual(actual[key], want) {
			t.Fatal("computed source metric changed", key, actual[key], want)
		}
	}
	total := float64(0)
	for _, item := range actual["weekly"].([]any) {
		total += item.(map[string]any)["deploys"].(float64)
	}
	if total != float64(len(actual["deployments"].([]any))) {
		t.Fatal("actual weekly/deployment source signals differ", total)
	}
}

func TestPluginBusinessRustDORAAnalyzeActualOwnedProviderAndReinstall(t *testing.T) {
	pluginBusinessPrivateHome(t)
	binary := pluginBusinessBinary(t, "OTTO_DORA_PLUGIN_BIN")
	f := newFixture(t)
	repo := pluginBusinessCurrentDORARepo(t)
	if _, err := f.store.Writer.Exec("UPDATE repos SET path=? WHERE id='repo'", repo); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	records := t.TempDir()
	control := filepath.Join(dir, "provider-mode")
	if err := os.WriteFile(control, []byte("success\n"), 0600); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	wrapper := filepath.Join(dir, "private DORA provider")
	script := "#!/bin/sh\nIFS= read -r mode < " + quote(control) + "\ncase \"$mode\" in failure) export OTTO_PLUGIN_CODEX_TEST_CHILD=1 OTTO_PLUGIN_CODEX_TEST_MODE=error; exec " + quote(executable) + " \"$@\";; *) exec " + quote(executable) + " -test.run='^TestPluginBusinessCodexChild$' -- \"$@\";; esac\n"
	if err = os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	runner, err := WithOwnedCodex(f.manager.Context(), HeadlessAgents{CodexBinary: wrapper, TempDir: t.TempDir(), Env: append(os.Environ(), "OTTO_PLUGIN_CODEX_TEST_CHILD=0", "OTTO_PLUGIN_BUSINESS_PROVIDER_CHILD=1", "OTTO_PLUGIN_PROVIDER_RECORDS="+records, "GORACE=atexit_sleep_ms=0")})
	if err != nil {
		t.Fatal(err)
	}
	f.handler.(*Handler).o.Host.(*SQLHost).agents = runner
	if err = settings.New(f.store).Put(context.Background(), settings.DefaultProviderKey, []byte(`"codex"`)); err != nil {
		t.Fatal(err)
	}
	retainPluginBusinessFixture(t, f)
	pluginBusinessInstall(t, f, "dora-metrics", []string{binary})
	pluginBusinessJSON(t, f, "dora-metrics", "PUT", "/config", map[string]any{"deploy_tag_pattern": "DEPLOYED"}, 200)
	baseline := pluginBusinessJSON(t, f, "dora-metrics", "GET", "/metrics?repo=repo&days=365", nil, 200)
	if frequency, ok := baseline["df_per_week"].(float64); !ok || frequency <= 0 {
		t.Fatal("DORA analyze fixture lacks actual deployed git signal", baseline["df_per_week"])
	}
	analyzed := pluginBusinessJSON(t, f, "dora-metrics", "POST", "/analyze", map[string]any{"repo": "repo", "days": 1000}, 200)
	analyzedMetrics := analyzed["metrics"].(map[string]any)
	pluginBusinessSameDORAMetrics(t, analyzedMetrics, baseline)
	if analyzed["summary"] != "private coach: focus WIP" {
		t.Fatal("actual DORA/provider summary or computed metrics lost")
	}
	files, err := os.ReadDir(records)
	if err != nil || len(files) != 1 {
		t.Fatal("actual DORA provider process was not reached exactly once", len(files), err)
	}
	raw, err := os.ReadFile(filepath.Join(records, files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]string
	if err = json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	prompt := record["prompt"]
	offset := strings.LastIndex(prompt, "\n\n{")
	if record["kind"] != "analysis" || !strings.Contains(prompt, "delivery-performance analyst") || !strings.Contains(prompt, "over 365 days") || offset < 0 {
		t.Fatal("actual source DORA prompt/provider boundary lost")
	}
	var promptMetrics map[string]any
	if err = json.Unmarshal([]byte(prompt[offset+2:]), &promptMetrics); err != nil || !reflect.DeepEqual(promptMetrics, analyzedMetrics) {
		t.Fatal("provider did not receive actual computed source metrics", err)
	}
	pluginBusinessJSON(t, f, "dora-metrics", "POST", "/analyze", map[string]any{"repo": "missing"}, 404)
	files, err = os.ReadDir(records)
	if err != nil || len(files) != 1 {
		t.Fatal("missing repo incorrectly ran provider", len(files), err)
	}
	if err = os.WriteFile(control, []byte("failure\n"), 0600); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, "POST", "/api/v1/plugins/dora-metrics/analyze", f.rootToken, []byte(`{"repo":"repo","days":365}`))
	body := read(t, response)
	if response.StatusCode != 502 || !strings.Contains(string(body), "agent run failed") {
		t.Fatal("actual nonzero provider did not reach source DORA failure", response.StatusCode, string(body))
	}
	if err = os.WriteFile(control, []byte("success\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pluginBusinessReinstallHTTP(t, f, "dora-metrics", []string{binary})
	config := pluginBusinessJSON(t, f, "dora-metrics", "GET", "/config", nil, 200)
	if config["deploy_tag_pattern"] != "DEPLOYED" {
		t.Fatal("actual Rust config lost across HTTP reinstall")
	}
	after := pluginBusinessJSON(t, f, "dora-metrics", "POST", "/analyze", map[string]any{"repo": "repo", "days": 365}, 200)
	pluginBusinessSameDORAMetrics(t, after["metrics"].(map[string]any), baseline)
	if after["summary"] != analyzed["summary"] {
		t.Fatal("actual Rust analyze/repo state lost after replacement")
	}
}

func TestPluginBusinessNodeActualJiraStopAndHTTPReinstallRetainsState(t *testing.T) {
	pluginBusinessPrivateHome(t)
	// Existing source fixture override: tick500ms with50ms due interval. Keeping
	// auto-scan ENABLED makes persisted pause, rather than disabled config, causal.
	t.Setenv("OTTO_TP_AUTOSCAN_MS", "50")
	node := pluginBusinessBinary(t, "OTTO_NODE_PLUGIN_BIN")
	f := newFixture(t)
	repo := nodeBusinessRepo(t)
	if _, err := f.store.Writer.Exec("UPDATE repos SET path=? WHERE id='repo'", repo); err != nil {
		t.Fatal(err)
	}
	started, aborted := make(chan struct{}), make(chan struct{})
	var once, abortOnce sync.Once
	var fields atomic.Int32
	jira := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, ok := r.BasicAuth()
		if !ok || user != "fixture@example.test" || token != "test-jira-secret" {
			t.Error("actual SQLHost credentials did not reach private Jira")
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/3/field" {
			fields.Add(1)
			_, _ = fmt.Fprint(w, "[")
			w.(http.Flusher).Flush()
			once.Do(func() { close(started) })
			<-r.Context().Done()
			abortOnce.Do(func() { close(aborted) })
			return
		}
		_, _ = fmt.Fprint(w, "[]")
	}))
	t.Cleanup(func() { jira.CloseClientConnections(); jira.Close() })
	if _, err := f.store.Writer.Exec("UPDATE issue_accounts SET api_base_url=? WHERE id='jira'", jira.URL); err != nil {
		t.Fatal(err)
	}
	retainPluginBusinessFixture(t, f)
	pluginBusinessInstall(t, f, "team-performance", []string{node, "server.js"})
	pluginBusinessJSON(t, f, "team-performance", "PUT", "/config", map[string]any{"pace_ms": 0, "auto_scan_minutes": 1, "estimate_enabled": false, "estimate_rubric": []string{"Retain actual cancel fixture"}}, 200)
	pluginBusinessJSON(t, f, "team-performance", "PUT", "/people", map[string]any{"people": map[string]any{"private-person": map[string]any{"name": "Private Name", "role": "Developer"}}}, 200)
	pluginBusinessJSON(t, f, "team-performance", "PUT", "/goals/scope", map[string]any{"account": "jira", "team": []any{map[string]any{"metric": "median_cycle_days", "target": 3}}, "roles": map[string]any{}}, 200)
	pluginBusinessJSON(t, f, "team-performance", "PUT", "/override", map[string]any{"account": "jira", "project": "TP", "key": "TP-1", "manual_days": 2, "est_days": 3, "est_reason": "Retain override"}, 200)
	pluginBusinessJSON(t, f, "team-performance", "POST", "/scan", map[string]any{"account": "jira", "project": "TP"}, 200)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("actual Node→SQLHost→Jira I/O was not reached")
	}
	stop := pluginBusinessJSON(t, f, "team-performance", "POST", "/scan/stop", map[string]any{"account": "jira"}, 200)
	if stop["state"] != "stopping" {
		t.Fatal("actual source Stop did not enter stopping", stop["state"])
	}
	var stopped map[string]any
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stopped = pluginBusinessJSON(t, f, "team-performance", "GET", "/scan/status?account=jira", nil, 200)
		if stopped["state"] == "stopped" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stopped["state"] != "stopped" || stopped["error"] != nil || stopped["last_scan"] != nil || stopped["retries"] != float64(0) {
		t.Fatal("actual Jira cancellation changed source job/error/watermark state", stopped)
	}
	select {
	case <-aborted:
	case <-time.After(2 * time.Second):
		t.Fatal("actual Jira socket did not observe abort")
	}
	if fields.Load() != 1 {
		t.Fatal("actual Stop retried canceled Jira I/O", fields.Load())
	}
	data := filepath.Join(pluginBusinessDataRoot(t, f), "plugins", "team-performance")
	before := map[string][]byte{}
	for _, path := range []string{"config.json", "people.json", "goals/scope__jira.json", "overrides/jira__TP.json", "last_scan.json"} {
		raw, err := os.ReadFile(filepath.Join(data, path))
		if err != nil {
			t.Fatal(err)
		}
		before[path] = raw
	}
	var last map[string]any
	if err := json.Unmarshal(before["last_scan.json"], &last); err != nil || last["paused"] != true {
		t.Fatal("Stop did not persist source auto-scan pause", err)
	}
	pluginBusinessReinstallHTTP(t, f, "team-performance", []string{node, "server.js"})
	for path, want := range before {
		raw, err := os.ReadFile(filepath.Join(data, path))
		if err != nil || string(raw) != string(want) {
			t.Fatal("source state changed across actual HTTP reinstall", path, err)
		}
	}
	config := pluginBusinessJSON(t, f, "team-performance", "GET", "/config", nil, 200)
	if config["estimate_rubric"].([]any)[0] != "Retain actual cancel fixture" {
		t.Fatal("actual Node config lost after reinstall")
	}
	people := pluginBusinessJSON(t, f, "team-performance", "GET", "/people", nil, 200)
	if people["people"].(map[string]any)["private-person"].(map[string]any)["name"] != "Private Name" {
		t.Fatal("actual Node people lost after reinstall")
	}
	scope := pluginBusinessJSON(t, f, "team-performance", "GET", "/goals/scope?account=jira", nil, 200)
	if len(scope["team"].([]any)) != 1 {
		t.Fatal("actual Node goals lost after reinstall")
	}
	// Keep enabled cron due across more than two scheduled tick intervals.
	time.Sleep(1200 * time.Millisecond)
	status := pluginBusinessJSON(t, f, "team-performance", "GET", "/scan/status?account=jira", nil, 200)
	if status["state"] != "idle" || fields.Load() != 1 {
		t.Fatal("reinstall improperly resumed a paused scan", status, fields.Load())
	}
}

func TestPluginBusinessGoActualHTTPReinstallAndRemoveRetainsFiles(t *testing.T) {
	pluginBusinessPrivateHome(t)
	binary := pluginBusinessBinary(t, "OTTO_GO_PLUGIN_BIN")
	f := newFixture(t)
	retainPluginBusinessFixture(t, f)
	pluginBusinessInstall(t, f, "go-compat-fixture", []string{binary})
	pluginBusinessJSON(t, f, "go-compat-fixture", "PUT", "/state", map[string]any{"retained": "actual Go replacement"}, 200)
	record := pluginBusinessReinstallHTTP(t, f, "go-compat-fixture", []string{binary})
	state := pluginBusinessJSON(t, f, "go-compat-fixture", "GET", "/state", nil, 200)
	if state["retained"] != "actual Go replacement" {
		t.Fatal("actual Go state lost across HTTP reinstall")
	}
	source := record.Source
	data := filepath.Join(pluginBusinessDataRoot(t, f), "plugins", "go-compat-fixture", "fixture-state.json")
	response := f.request(t, "DELETE", "/api/v1/plugin-admin/go-compat-fixture", f.rootToken, nil)
	if response.StatusCode != 204 {
		t.Fatal("actual Go remove failed", response.StatusCode, string(read(t, response)))
	}
	_ = read(t, response)
	for _, path := range []string{filepath.Join(source, "otto-plugin.json"), data} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("source remove deleted retained files", path, err)
		}
	}
	removed, err := f.manager.Registry().Get(context.Background(), "go-compat-fixture")
	if err != nil || removed != nil {
		t.Fatal("removed Go plugin row retained", err)
	}
	response = f.request(t, "GET", "/api/v1/plugin-host/repos", record.Token, nil)
	if response.StatusCode != 401 {
		t.Fatal("removed Go token still authorized", response.StatusCode)
	}
	_ = read(t, response)
}
