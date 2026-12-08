package outward

import (
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestSourceDangerousDetailConcreteTargets(t *testing.T) {
	for _, test := range []struct{ tool, raw, want string }{
		{"otto.create_scheduled_task", `{"name":"Nightly","schedule":{"cadence":"interval","every_min":"5"},"destination":{"type":"slack"},"prompt":"fixture"}`, "Recurring agent job 'Nightly' — cadence: interval (every 5 min); destination: slack; prompt: fixture"},
		{"query_db", `{"connection_id":"c","node":"db:main","statement":"SELECT synthetic"}`, "Run a database statement that may write, on connection 'c' (db:main): SELECT synthetic"},
		{"merge_pr", `{"number":"3","repo_id":"r","delete_source_branch":true}`, "MERGE PR #3 of repo 'r' (strategy: provider default, deleting the source branch)"},
		{"api_upsert_request", `{"name":"n","method":"pöst","url":"https://fixture.invalid","workspace_id":"w"}`, "Save API request 'n' (PöST https://fixture.invalid) in workspace 'w'"},
		{"api_execute", `{"request_id":"r","confirm":true}`, "API request 'r' executed against environment 'active' (confirm=true, confirm_new_host=false) in workspace '?'"},
		{"k8s_pod_http", `{"port":"80","workload":{"kind":"deployment","name":"x"}}`, `HTTP ? ? on port "80" of every pod of deployment/x in namespace '?' of cluster '?'`},
		{"design_link", `{"artifact_id":"a","rel":"references","dst_kind":"issue","dst_id":"K-1"}`, "Link design artifact 'a' references issue 'K-1'"},
		{"unknown", `{}`, "External agent requests the dangerous tool 'unknown'."},
	} {
		v, e := orderedjson.Decode([]byte(test.raw))
		if e != nil {
			t.Fatal(e)
		}
		if got := DangerousDetail(test.tool, v); got != test.want {
			t.Fatalf("%s: got %q want %q", test.tool, got, test.want)
		}
	}
	value := orderedjson.New()
	value.Set("text", strings.Repeat("界", 121))
	if got := DangerousDetail("send_message", value); got != "Send a message to agent session '?': "+strings.Repeat("界", 120) {
		t.Fatal("source scalar-char truncation changed")
	}
}

func TestSourceRepoReferenceToolList(t *testing.T) {
	expected := []string{"list_pr_reviews", "get_pr_checks", "get_pr_diff", "merge_pr", "git_status", "list_prs", "get_pr", "create_pr", "comment_pr", "start_pr_review", "open_pr_draft"}
	got := RepoRefTools()
	if strings.Join(got, ",") != strings.Join(expected, ",") {
		t.Fatal("source repo reference classification changed")
	}
	got[0] = "mutated"
	if RepoRefTools()[0] != expected[0] {
		t.Fatal("shared literal list escaped")
	}
}
