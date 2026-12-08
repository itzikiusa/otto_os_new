package mcpstdio

import (
	"testing"
	"time"
)

func TestToolsReadRouteSourceExplicitBindings(t *testing.T) {
	args := toolsValue(t, `{"account_id":"a","cluster_id":"c","bucket":"b","key":"k","database":"db","query":"q","group":"g","query_execution_id":"qe","query_id":"qi","kind":"pods","name":"p","artifact_id":"art","swarm_id":"sw","project_id":"pr","url":"queue"}`)
	cases := map[string]string{
		"swarm_list_projects": "/swarm/swarms/sw/projects", "swarm_list_tasks": "/swarm/projects/pr/tasks", "swarm_utilization": "/swarm/swarms/sw/utilization",
		"otto_search_memory": "/workspaces/ws/memory/search", "otto_list_repos": "/git/repos/directory?prefer_workspace_id=ws", "otto_usage_summary": "/usage/summary",
		"aws_list_accounts": "/aws/accounts", "aws_s3_list_buckets": "/aws/accounts/a/s3/buckets?", "aws_s3_list_objects": "/aws/accounts/a/s3/buckets/b/objects?",
		"aws_s3_preview": "/aws/accounts/a/s3/buckets/b/preview?key=k", "aws_sqs_list_queues": "/aws/accounts/a/sqs/queues?", "aws_sqs_peek": "/aws/accounts/a/sqs/queues/peek?",
		"aws_ec2_list_instances": "/aws/accounts/a/ec2/instances?", "aws_athena_list_tables": "/aws/accounts/a/athena/tables?database=db", "aws_athena_get_query": "/aws/accounts/a/athena/query/qe?",
		"aws_eks_list_clusters": "/aws/accounts/a/eks/clusters?", "aws_logs_list_groups": "/aws/accounts/a/logs/groups?", "aws_logs_filter": "/aws/accounts/a/logs/events?group=g",
		"aws_logs_insights": "/aws/accounts/a/logs/insights?", "aws_logs_get_insights": "/aws/accounts/a/logs/insights/qi?",
		"k8s_list_clusters": "/k8s/clusters", "k8s_get_resources": "/k8s/clusters/c/resources?kind=pods", "k8s_describe": "/k8s/clusters/c/resource?kind=pods&name=p",
		"k8s_health": "/k8s/clusters/c/monitor/health?", "k8s_pod_actions_list": "/k8s/clusters/c/pod-actions?", "k8s_top": "/k8s/clusters/c/metrics?",
		"design_list": "/design/artifacts?project_id=pr", "design_get": "/design/artifacts/art?content=true", "design_links": "/design/artifacts/art/links?dir=both", "design_search": "/design/search?q=q&project_id=pr",
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			call, err := toolsReadRoute(name, args, ptrString("ws"))
			if err != nil {
				t.Fatal(err)
			}
			if call.path != path || call.budget != 20*time.Second {
				t.Fatalf("source read path%s budget%s", call.path, call.budget)
			}
			wantPost := name == "otto_search_memory" || name == "aws_sqs_peek" || name == "aws_logs_insights"
			if call.post != wantPost {
				t.Fatal("source method differs")
			}
		})
	}
}
func TestToolsReadRouteSourceBudgetsBodiesAndErrorOrder(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		seconds int
	}{
		{`{}`, 25}, {`{"timeout_secs":1}`, 6}, {`{"timeout_secs":" +25 "}`, 30}, {`{"timeout_secs":0}`, 6}, {`{"timeout_secs":18446744073709551615}`, 30}, {`{"timeout_secs":1.0}`, 25}, {`{"timeout_secs":"invalid"}`, 25},
	} {
		if got := toolsWaitSessionBudget(toolsValue(t, tc.raw)); got != time.Duration(tc.seconds)*time.Second {
			t.Fatalf("wait source budget%s want%d", got, tc.seconds)
		}
	}
	call, err := toolsReadRoute("otto_wait_session", toolsValue(t, `{"session_id":"s","timeout_secs":25}`), nil)
	if err != nil || call.budget != 30*time.Second {
		t.Fatalf("long-poll budget %v %v", call, err)
	}
	call, err = toolsReadRoute("aws_logs_insights", toolsValue(t, `{"account_id":"a","query":"synthetic","start":"12","end":12.0,"limit":"7"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if serverValue(call.body, "start") != int64(0) || serverValue(call.body, "end") != int64(0) {
		t.Fatal("source start/end must not parse numeric strings or f64")
	}
	if _, present := serverField(call.body, "groups"); !present {
		t.Fatal("source default empty groups missing")
	}
	call, err = toolsReadRoute("aws_sqs_peek", toolsValue(t, `{"account_id":"a","url":"queue","max":"999"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if serverValue(call.body, "max") != uint64(10) {
		t.Fatal("source receive max1..10 clamp")
	}
	for _, name := range []string{"aws_logs_insights", "otto_search_memory", "aws_sqs_peek"} {
		_, err := toolsReadRoute(name, toolsValue(t, `{}`), nil)
		want := "missing required string argument `query`"
		if name == "aws_sqs_peek" {
			want = "missing required string argument `url`"
		}
		if err == nil || err.Error() != want {
			t.Fatalf("source evaluation-order %s error%v", name, err)
		}
	}
}
