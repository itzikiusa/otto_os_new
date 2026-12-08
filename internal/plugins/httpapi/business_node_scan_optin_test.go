package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"otto/internal/gitcmd"
	"otto/internal/settings"
)

// A real private Codex CLI protocol peer, invoked only by the real HeadlessAgents
// command owner. Deterministic fixture text is NOT an application callback.
func TestPluginBusinessCodexChild(t *testing.T) {
	if os.Getenv("OTTO_PLUGIN_BUSINESS_PROVIDER_CHILD") != "1" {
		return
	}
	args := os.Args
	output, prompt := "", ""
	for i, a := range args {
		if a == "--output-last-message" && i+1 < len(args) {
			output = args[i+1]
		}
		if a == "--" && i+1 < len(args) {
			prompt = args[len(args)-1]
		}
	}
	if output == "" || prompt == "" {
		os.Exit(31)
	}
	kind, reply := "analysis", "private coach: focus WIP"
	if strings.Contains(prompt, "STRICT JSON") {
		kind = "estimate"
		values := []map[string]any{}
		for _, match := range regexp.MustCompile(`key=(\S+)`).FindAllStringSubmatch(prompt, -1) {
			values = append(values, map[string]any{"key": match[1], "days": 2, "routine": match[1] == "TP-6"})
		}
		raw, _ := json.Marshal(values)
		reply = string(raw)
	} else if strings.Contains(prompt, "OUTPUT FORMAT (overrides any format above)") {
		kind = "report"
		reply = `{"summary":"Private provider narrative completed.","strengths":["Private strength"],"goals":["Private goal"]}`
	}
	record, _ := json.Marshal(map[string]string{"kind": kind, "prompt": prompt})
	if e := os.WriteFile(filepath.Join(os.Getenv("OTTO_PLUGIN_PROVIDER_RECORDS"), filepath.Base(output)+".json"), record, 0600); e != nil {
		os.Exit(32)
	}
	if e := os.WriteFile(output, []byte(reply), 0600); e != nil {
		os.Exit(33)
	}
	os.Exit(0)
}

func nodeBusinessJira(t *testing.T, node string) (string, string) {
	t.Helper()
	module, e := filepath.Abs(filepath.Join("..", "..", "..", "examples", "plugins", "team-performance", "test", "fixtures", "mock-jira.js"))
	if e != nil {
		t.Fatal(e)
	}
	script, e := filepath.Abs(filepath.Join("testdata", "team-performance-jira-fixture.cjs"))
	if e != nil {
		t.Fatal(e)
	}
	ready := filepath.Join(t.TempDir(), "ready.json")
	cmd := exec.Command(node, script)
	cmd.Env = append(os.Environ(), "OTTO_PLUGIN_JIRA_FIXTURE_MODULE="+module, "OTTO_PLUGIN_JIRA_FIXTURE_READY="+ready)
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	cmd.Stdout = io.Discard
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("owned Jira fixture failed to join")
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if raw, e := os.ReadFile(ready); e == nil {
			var ports struct {
				Jira    int `json:"jira_port"`
				Control int `json:"control_port"`
			}
			if e = json.Unmarshal(raw, &ports); e != nil {
				t.Fatal(e)
			}
			if ports.Jira <= 0 || ports.Control <= 0 {
				t.Fatal("private fixture invalid ports")
			}
			return fmt.Sprintf("http://127.0.0.1:%d", ports.Jira), fmt.Sprintf("http://127.0.0.1:%d", ports.Control)
		}
		select {
		case e := <-done:
			done <- e
			t.Fatalf("owned Jira fixture exited: %v %s", e, diagnostics.String())
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("owned Jira fixture not ready")
	return "", ""
}
func nodeBusinessControl(t *testing.T, origin, method, path string, body any) map[string]any {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, e := http.NewRequest(method, origin+path, bytes.NewReader(raw))
	if e != nil {
		t.Fatal(e)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	res, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal("private fixture control", res.StatusCode)
	}
	var value map[string]any
	if e = json.NewDecoder(res.Body).Decode(&value); e != nil {
		t.Fatal(e)
	}
	return value
}
func nodeBusinessRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git := func(stamp string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := gitcmd.HardenedCommand(ctx, append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if raw, e := cmd.CombinedOutput(); e != nil {
			t.Fatal("private source git timeline", e, string(raw))
		}
	}
	commit := func(message, stamp string) {
		t.Helper()
		file, e := os.OpenFile(filepath.Join(dir, "f.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if e != nil {
			t.Fatal(e)
		}
		_, e = file.WriteString(message + "\n")
		ce := file.Close()
		if e != nil || ce != nil {
			t.Fatal(e, ce)
		}
		git(stamp, "add", ".")
		git(stamp, "commit", "-q", "-m", message)
	}
	git("2026-05-01T09:00:00Z", "init", "-q", "-b", "main")
	commit("init", "2026-05-01T09:00:00Z")
	git("2026-05-01T09:00:00Z", "checkout", "-q", "-b", "develop")
	for _, v := range [][3]string{{"TP-1", "2026-06-02T12:00:00Z", "2026-06-05T11:00:00Z"}, {"TP-2", "2026-06-09T10:00:00Z", "2026-06-10T16:00:00Z"}, {"TP-3", "2026-06-11T10:00:00Z", "2026-06-16T11:00:00Z"}, {"TP-4", "2026-06-05T10:00:00Z", "2026-06-10T10:00:00Z"}, {"TP-6", "2026-06-18T10:00:00Z", "2026-06-19T10:00:00Z"}} {
		branch := "feature/" + v[0] + "-work"
		git(v[1], "checkout", "-q", "-b", branch)
		commit(v[0]+": implement", v[1])
		git(v[2], "checkout", "-q", "develop")
		git(v[2], "merge", "-q", "--no-ff", "-m", "Merge branch '"+branch+"' into develop", branch)
	}
	git("2026-06-24T15:00:00Z", "checkout", "-q", "-b", "feature/TP-7-wip")
	commit("TP-7: wip", "2026-06-24T15:00:00Z")
	git("2026-06-24T15:00:00Z", "checkout", "-q", "develop")
	git("2026-06-20T10:00:00Z", "checkout", "-q", "-b", "feature/nightly-e2e-suite")
	commit("nightly suite runner", "2026-06-20T10:00:00Z")
	commit("nightly suite reports", "2026-06-21T10:00:00Z")
	git("2026-06-22T09:00:00Z", "checkout", "-q", "develop")
	git("2026-06-22T09:00:00Z", "merge", "-q", "--no-ff", "-m", "Merged in feature/nightly-e2e-suite (pull request #9)", "feature/nightly-e2e-suite")
	git("2026-06-23T09:00:00Z", "tag", "-a", "v1.0-abc-DEPLOYED", "-m", "prod")
	return dir
}
func nodeBusinessWait(t *testing.T, f *fixture, path string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		state := pluginBusinessJSON(t, f, "team-performance", "GET", path, nil, 200)
		s, _ := state["state"].(string)
		if s == "done" {
			return state
		}
		if s == "error" {
			t.Fatal("actual Node job failed", state)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("actual Node job deadline")
	return nil
}

func TestPluginBusinessNodeFullScanProviderReportAndIncrementalRecovery(t *testing.T) {
	pluginBusinessPrivateHome(t)
	node := pluginBusinessBinary(t, "OTTO_NODE_PLUGIN_BIN")
	jira, control := nodeBusinessJira(t, node)
	f := newFixture(t)
	repo := nodeBusinessRepo(t)
	if _, e := f.store.Writer.Exec("UPDATE repos SET name='fixture',path=? WHERE id='repo'", repo); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.Exec("UPDATE issue_accounts SET api_base_url=? WHERE id='jira'", jira); e != nil {
		t.Fatal(e)
	}
	records := t.TempDir()
	executable, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
	wrapper := filepath.Join(t.TempDir(), "owned codex protocol")
	if e = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec "+quote(executable)+" -test.run='^TestPluginBusinessCodexChild$' -- \"$@\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	host := f.handler.(*Handler).o.Host.(*SQLHost)
	host.agents, e = WithOwnedCodex(context.Background(), HeadlessAgents{CodexBinary: wrapper, TempDir: t.TempDir(), Env: append(os.Environ(), "OTTO_PLUGIN_BUSINESS_PROVIDER_CHILD=1", "OTTO_PLUGIN_PROVIDER_RECORDS="+records, "GORACE=atexit_sleep_ms=0")})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := host.closeOwnedAgents(ctx); e != nil {
			t.Error(e)
		}
	})
	if e = settings.New(f.store).Put(context.Background(), settings.DefaultProviderKey, []byte(`"codex"`)); e != nil {
		t.Fatal(e)
	}
	retainPluginBusinessFixture(t, f)
	pluginBusinessInstall(t, f, "team-performance", []string{node, "server.js"})
	pluginBusinessJSON(t, f, "team-performance", "PUT", "/config", map[string]any{"pace_ms": 0, "auto_scan_minutes": 0, "estimate_since": "2026-01-01", "estimate_workers": []any{map[string]any{"provider": "codex", "model": "private-estimator"}}, "estimate_summarizer": map[string]any{"provider": "codex", "model": "private-summary"}}, 200)
	pluginBusinessJSON(t, f, "team-performance", "POST", "/scan", map[string]any{"account": "jira", "project": "TP"}, 200)
	scan := nodeBusinessWait(t, f, "/scan/status?account=jira&project=TP")
	if scan["errors"] != float64(0) {
		t.Fatal("source scan errors", scan)
	}
	overview := pluginBusinessJSON(t, f, "team-performance", "GET", "/overview?account=jira&projects=TP&since=0", nil, 200)
	if overview["completed"] != float64(6) || overview["open"] != float64(2) || overview["capped"] != false {
		t.Fatal("source six completed/two open", overview)
	}
	if overview["target_used"].(map[string]any)["fixture"] != "develop" {
		t.Fatal("source actual git target", overview["target_used"])
	}
	for _, row := range overview["assignees"].([]any) {
		person := row.(map[string]any)
		if person["completed"] != float64(3) || person["weighted_done"].(float64) <= 0 {
			t.Fatal("source per-person/real provider estimates", person)
		}
	}
	alice := pluginBusinessJSON(t, f, "team-performance", "GET", "/assignee?account=jira&projects=TP&assignee=u-alice&since=0", nil, 200)
	if len(alice["completed"].([]any)) != 3 || len(alice["open"].([]any)) != 1 {
		t.Fatal("source Alice task split", alice)
	}
	var first map[string]any
	for _, row := range alice["completed"].([]any) {
		v := row.(map[string]any)
		if v["key"] == "TP-1" {
			first = v
		}
	}
	if first == nil || first["est_days_ai"] != float64(2) || first["delivered_at"].(float64) <= 0 {
		t.Fatal("actual provider result / git delivery", first)
	}
	pluginBusinessJSON(t, f, "team-performance", "PUT", "/override", map[string]any{"account": "jira", "project": "TP", "key": "TP-1", "est_days": 5, "est_reason": "Private cross-service correction"}, 200)
	alice = pluginBusinessJSON(t, f, "team-performance", "GET", "/assignee?account=jira&projects=TP&assignee=u-alice&since=0", nil, 200)
	for _, row := range alice["completed"].([]any) {
		v := row.(map[string]any)
		if v["key"] == "TP-1" && (v["est_days_ai"] != float64(5) || v["est_ai_original"] != float64(2) || v["est_overridden"] != true) {
			t.Fatal("source estimate correction", v)
		}
	}
	// The original fixture's counters prove real incremental detail selection.
	before := nodeBusinessControl(t, control, "GET", "/hits", nil)["issue"].(map[string]any)
	nodeBusinessControl(t, control, "POST", "/touch", map[string]any{"key": "TP-1", "at": time.Now().UTC().Add(time.Minute).Format(time.RFC3339)})
	pluginBusinessJSON(t, f, "team-performance", "POST", "/scan", map[string]any{"account": "jira", "project": "TP"}, 200)
	nodeBusinessWait(t, f, "/scan/status?account=jira&project=TP")
	after := nodeBusinessControl(t, control, "GET", "/hits", nil)["issue"].(map[string]any)
	for key, old := range before {
		want := old.(float64)
		if key == "TP-1" {
			want++
		}
		if after[key] != want {
			t.Fatal("source incremental fetched wrong detail", key, old, after[key])
		}
	}
	start := pluginBusinessJSON(t, f, "team-performance", "POST", "/report", map[string]any{"account": "jira", "scope": "team", "kind": "month", "year": 2026, "month": 6, "mask": true, "mask_tasks": true}, 200)
	report := nodeBusinessWait(t, f, "/report/status?job="+url.QueryEscape(start["job"].(string)))
	entry := report["report"].(map[string]any)
	if entry["report_scope"] != "team" || entry["masked"] != true || !strings.Contains(entry["label"].(string), "Jun 2026") {
		t.Fatal("source saved report metadata", entry)
	}
	html := pluginBusinessJSON(t, f, "team-performance", "GET", "/report/html?account=jira&id="+url.QueryEscape(entry["id"].(string)), nil, 200)["html"].(string)
	if !strings.HasPrefix(html, "<!doctype html>") || !strings.Contains(html, "Private provider narrative completed.") || strings.Contains(html, "TP-1") || strings.Contains(html, "Alice") {
		t.Fatal("source actual report narrative/masking", len(html))
	}
	seen := map[string]int{}
	files, e := os.ReadDir(records)
	if e != nil {
		t.Fatal(e)
	}
	for _, file := range files {
		raw, e := os.ReadFile(filepath.Join(records, file.Name()))
		if e != nil {
			t.Fatal(e)
		}
		var r map[string]string
		if e = json.Unmarshal(raw, &r); e != nil {
			t.Fatal(e)
		}
		seen[r["kind"]]++
	}
	if seen["estimate"] == 0 || seen["report"] == 0 {
		t.Fatal("real provider process protocols not reached", seen)
	}
	if e = f.manager.Disable(context.Background(), "team-performance"); e != nil {
		t.Fatal(e)
	}
	if _, e = f.manager.Enable(context.Background(), "team-performance"); e != nil {
		t.Fatal(e)
	}
	saved := pluginBusinessJSON(t, f, "team-performance", "GET", "/reports?account=jira&scope=team", nil, 200)
	found := false
	for _, row := range saved["reports"].([]any) {
		if row.(map[string]any)["id"] == entry["id"] {
			found = true
		}
	}
	if !found {
		t.Fatal("source report lost across actual Node restart")
	}

	// Stronger replacement proof is additional to every original restart assertion.
	pluginBusinessReinstallHTTP(t, f, "team-performance", []string{node, "server.js"})
	replacementReports := pluginBusinessJSON(t, f, "team-performance", "GET", "/reports?account=jira&scope=team", nil, 200)
	replacementFound := false
	for _, row := range replacementReports["reports"].([]any) {
		if row.(map[string]any)["id"] == entry["id"] {
			replacementFound = true
		}
	}
	if !replacementFound {
		t.Fatal("actual HTTP reinstall lost original saved report index")
	}
	replacementHTML := pluginBusinessJSON(t, f, "team-performance", "GET", "/report/html?account=jira&id="+url.QueryEscape(entry["id"].(string)), nil, 200)["html"].(string)
	if replacementHTML != html {
		t.Fatal("actual HTTP reinstall changed persisted report HTML")
	}
	replacementOverview := pluginBusinessJSON(t, f, "team-performance", "GET", "/overview?account=jira&projects=TP&since=0", nil, 200)
	if replacementOverview["completed"] != float64(6) || replacementOverview["open"] != float64(2) {
		t.Fatal("actual HTTP reinstall lost scan corpus", replacementOverview)
	}
	replacementAlice := pluginBusinessJSON(t, f, "team-performance", "GET", "/assignee?account=jira&projects=TP&assignee=u-alice&since=0", nil, 200)
	correctedAfterReplacement := false
	for _, row := range replacementAlice["completed"].([]any) {
		value := row.(map[string]any)
		if value["key"] == "TP-1" {
			correctedAfterReplacement = value["est_days_ai"] == float64(5) && value["est_ai_original"] == float64(2) && value["est_overridden"] == true
		}
	}
	if !correctedAfterReplacement {
		t.Fatal("actual HTTP reinstall lost provider estimates/manual correction")
	}
}
