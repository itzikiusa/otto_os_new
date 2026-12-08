package jenkins

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

// Same nested folder, failed build and unloaded branch as the native test.
const treeFixture = `{"jobs":[{"_class":"com.cloudbees.hudson.plugins.folder.Folder","name":"team","jobs":[
	{"_class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","name":"app","color":"red",
	 "lastBuild":{"number":7,"result":"FAILURE","building":false,"timestamp":5,"duration":9}},
	{"_class":"org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject","name":"svc"}]}]}`

func requireJSON(t *testing.T, value any, want string) {
	t.Helper()
	actual, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	a, err := decodeValue(string(actual))
	if err != nil {
		t.Fatal(err)
	}
	b, err := decodeValue(want)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("response differs\ngot: %s\nwant: %s", actual, want)
	}
}

func TestClassesMapToKindsAndFullNamesNest(t *testing.T) {
	result, err := Project(Input{Operation: "job_tree_page", Body: treeFixture, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	requireJSON(t, result, `{"jobs":[{"name":"team","full_name":"team","kind":"folder","class":"com.cloudbees.hudson.plugins.folder.Folder","children":[
		{"name":"app","full_name":"team/app","kind":"pipeline","class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","color":"red","last_build":{"number":7,"result":"FAILURE","building":false,"timestamp":5,"duration_ms":9}},
		{"name":"svc","full_name":"team/svc","kind":"multibranch","class":"org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject"}]}]}`)
}

func TestJobPageOffsetAndNestedContinuation(t *testing.T) {
	children := make([]json.RawMessage, 501)
	for index := range children {
		children[index] = json.RawMessage(fmt.Sprintf(`{"name":"job%d"}`, index))
	}
	body, err := json.Marshal(map[string]any{"jobs": []any{
		map[string]any{"name": "team", "jobs": children},
		map[string]any{"name": "next", "jobs": []any{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := projectJobPage(Input{Body: string(body), Parent: "/org/", Offset: 500, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	node := out.Jobs[0]
	if !out.HasMore || *out.NextOffset != 501 || node.FullName != "org/team" ||
		!node.ChildrenHasMore || *node.ChildrenNextOffset != 500 || len(*node.Children) != 500 {
		t.Fatal("bad outer or recursive continuation")
	}
}

func TestJobsAndBuildsRejectMalformedKnownFields(t *testing.T) {
	for _, body := range []string{
		`{"jobs":[{"Name":"app"}]}`,
		`{"jobs":[{"name":"first","name":"duplicate"}]}`,
		`{"jobs":[{"name":"first"},{"name":null}]}`,
		`{"jobs":null}`,
	} {
		if _, err := projectJobPage(Input{Body: body, Limit: 1}); err == nil {
			t.Fatalf("malformed job page accepted: %s", body)
		}
	}
	got, err := projectBuilds(`{"builds":[{"number":18446744073709551615,"duration":30},{"number":90,"building":true,"timestamp":2,"result":null}]}`)
	if err != nil {
		t.Fatal(err)
	}
	requireJSON(t, got, `[{"number":18446744073709551615,"result":null,"building":false,"timestamp":0,"duration_ms":30},{"number":90,"result":null,"building":true,"timestamp":2,"duration_ms":0}]`)
}

func TestStatusSummaryAndPagedInventory(t *testing.T) {
	one := uint64(1)
	input := Input{
		Operation:   "status_summary",
		Body:        `{"items":[{"id":17,"task":{"name":"one"},"why":"queue","inQueueSince":5},{"id":20,"task":{"name":"two"},"blocked":true}]}`,
		AgentsBody:  `{"busyExecutors":1,"totalExecutors":4,"computer":[{"displayName":"online","numExecutors":2,"idle":false,"assignedLabels":[{"name":"linux"},{"x":false}]},{"displayName":"offline","offline":true,"offlineCauseReason":"","temporarilyOffline":true,"numExecutors":2}]}`,
		QueueOffset: 1, QueueLimit: &one, AgentLimit: &one,
	}
	summary, err := Project(input)
	if err != nil {
		t.Fatal(err)
	}
	requireJSON(t, summary, `{"queue":[],"agents":{"busy_executors":1,"total_executors":4,"agents":[]},"summary_only":true,"queue_count":2,"agents_online":1,"agents_total":2}`)
	input.Operation = "status"
	full, err := Project(input)
	if err != nil {
		t.Fatal(err)
	}
	requireJSON(t, full, `{"queue":[{"id":20,"task":"two","blocked":true,"stuck":false,"in_queue_since":0}],"agents":{"busy_executors":1,"total_executors":4,"agents":[{"name":"online","offline":false,"temporarily_offline":false,"executors":2,"idle":false,"labels":["linux"]}]},"queue_count":2,"agents_online":1,"agents_total":2,"queue_has_more":false,"agents_has_more":true}`)
}

func TestQueueItemFlattening(t *testing.T) {
	output, err := Project(Input{Operation: "queue_item", Body: `{"id":4,"task":{"name":"app"},"inQueueSince":-5,"cancelled":true,"executable":{"number":9}}`})
	if err != nil {
		t.Fatal(err)
	}
	requireJSON(t, output, `{"id":4,"task":"app","in_queue_since":-5,"blocked":false,"stuck":false,"cancelled":true,"build_number":9}`)
}
