package mcpstdio

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

type toolsReadCall struct {
	post   bool
	path   string
	body   any
	budget time.Duration
}

func toolsWaitSessionBudget(args any) time.Duration {
	seconds := uint64(20)
	if value := outward.U64Lenient(serverValue(args, "timeout_secs")); value != nil {
		seconds = *value
	}
	if seconds < 1 {
		seconds = 1
	}
	if seconds > 25 {
		seconds = 25
	}
	return time.Duration(seconds)*time.Second + 5*time.Second
}
func toolsReadRoute(name string, args any, workspace *string) (*toolsReadCall, error) {
	twin, err := toolsTwinRoute(name, args, workspace, nil)
	if err != nil {
		return nil, err
	}
	if twin != nil {
		call := &toolsReadCall{path: twin.path, budget: toolsCallTimeout}
		switch twin.method {
		case "GET":
		case "POST":
			call.post = true
			call.body = twin.body
			if call.body == nil {
				call.body = orderedjson.New()
			}
		default:
			return nil, fmt.Errorf("%s: the outward twin is not a read", name)
		}
		if name == "otto_wait_session" {
			call.budget = toolsWaitSessionBudget(args)
		}
		return call, nil
	}
	required := func(key string) string {
		value, e := toolsArgString(args, key)
		if err == nil {
			err = e
		}
		return value
	}
	seg := func(key string) string { return outward.Segment(required(key)) }
	ws := func() string {
		if workspace == nil || *workspace == "" {
			if err == nil {
				err = errors.New("no workspace context (OTTO_WORKSPACE_ID unset)")
			}
			return ""
		}
		return outward.Segment(*workspace)
	}
	query := func(pairs ...[2]string) string { return toolsOptQuery(args, pairs) }
	trimQuery := func(pairs ...[2]string) string { return strings.TrimLeft(query(pairs...), "&") }
	call := &toolsReadCall{budget: toolsCallTimeout}
	switch name {
	case "swarm_list_projects":
		call.path = "/swarm/swarms/" + seg("swarm_id") + "/projects"
	case "swarm_list_tasks":
		call.path = "/swarm/projects/" + seg("project_id") + "/tasks"
	case "swarm_utilization":
		call.path = "/swarm/swarms/" + seg("swarm_id") + "/utilization"
	case "otto_search_memory":
		text := required("query")
		k := uint64(20)
		if value := outward.U64Lenient(serverValue(args, "k")); value != nil {
			k = *value
		}
		call.post = true
		call.body = serverObject(orderedjson.Entry{Key: "text", Value: text}, orderedjson.Entry{Key: "k", Value: k})
		call.path = "/workspaces/" + ws() + "/memory/search"
	case "otto_list_repos":
		q := query([2]string{"workspace_id", "workspace_id"})
		if workspace != nil && *workspace != "" {
			q += "&prefer_workspace_id=" + outward.Segment(*workspace)
		}
		call.path = "/git/repos/directory"
		if q != "" {
			call.path += "?" + strings.TrimLeft(q, "&")
		}
	case "otto_usage_summary":
		call.path = "/usage/summary"
		if q := trimQuery([2]string{"days", "days"}, [2]string{"otto_only", "otto_only"}); q != "" {
			call.path += "?" + q
		}
	case "aws_list_accounts":
		call.path = "/aws/accounts"
	case "aws_s3_list_buckets":
		call.path = "/aws/accounts/" + seg("account_id") + "/s3/buckets?" + trimQuery([2]string{"region", "region"})
	case "aws_s3_list_objects":
		call.path = "/aws/accounts/" + seg("account_id") + "/s3/buckets/" + seg("bucket") + "/objects?" + trimQuery([2]string{"prefix", "prefix"}, [2]string{"token", "token"}, [2]string{"max", "max"}, [2]string{"region", "region"})
	case "aws_s3_preview":
		call.path = "/aws/accounts/" + seg("account_id") + "/s3/buckets/" + seg("bucket") + "/preview?key=" + seg("key") + query([2]string{"max_bytes", "max_bytes"}, [2]string{"region", "region"})
	case "aws_sqs_list_queues":
		call.path = "/aws/accounts/" + seg("account_id") + "/sqs/queues?" + trimQuery([2]string{"prefix", "prefix"}, [2]string{"region", "region"})
	case "aws_sqs_peek":
		body := serverObject(orderedjson.Entry{Key: "url", Value: required("url")}, orderedjson.Entry{Key: "visibility_timeout", Value: 0})
		if n := outward.U64Lenient(serverValue(args, "max")); n != nil {
			max := *n
			if max < 1 {
				max = 1
			}
			if max > 10 {
				max = 10
			}
			body.Set("max", max)
		}
		call.post = true
		call.body = body
		call.path = "/aws/accounts/" + seg("account_id") + "/sqs/queues/peek?" + trimQuery([2]string{"region", "region"})
	case "aws_ec2_list_instances":
		call.path = "/aws/accounts/" + seg("account_id") + "/ec2/instances?" + trimQuery([2]string{"region", "region"}, [2]string{"state", "state"}, [2]string{"q", "q"})
	case "aws_athena_list_tables":
		call.path = "/aws/accounts/" + seg("account_id") + "/athena/tables?database=" + seg("database") + query([2]string{"catalog", "catalog"}, [2]string{"region", "region"})
	case "aws_athena_get_query":
		call.path = "/aws/accounts/" + seg("account_id") + "/athena/query/" + seg("query_execution_id") + "?" + trimQuery([2]string{"token", "token"}, [2]string{"max", "max"}, [2]string{"region", "region"})
	case "aws_eks_list_clusters":
		call.path = "/aws/accounts/" + seg("account_id") + "/eks/clusters?" + trimQuery([2]string{"region", "region"})
	case "aws_logs_list_groups":
		call.path = "/aws/accounts/" + seg("account_id") + "/logs/groups?" + trimQuery([2]string{"prefix", "prefix"}, [2]string{"token", "token"}, [2]string{"max", "max"}, [2]string{"region", "region"})
	case "aws_logs_filter":
		call.path = "/aws/accounts/" + seg("account_id") + "/logs/events?group=" + seg("group") + query([2]string{"pattern", "pattern"}, [2]string{"streams", "streams"}, [2]string{"start", "start"}, [2]string{"end", "end"}, [2]string{"token", "token"}, [2]string{"max", "max"}, [2]string{"region", "region"})
	case "aws_logs_insights":
		groups, present := serverField(args, "groups")
		if !present {
			groups = []any{}
		}
		body := serverObject(orderedjson.Entry{Key: "groups", Value: orderedjson.Clone(groups)}, orderedjson.Entry{Key: "query", Value: required("query")}, orderedjson.Entry{Key: "start", Value: toolsStrictJSONI64(serverValue(args, "start"))}, orderedjson.Entry{Key: "end", Value: toolsStrictJSONI64(serverValue(args, "end"))})
		if limit := outward.U64Lenient(serverValue(args, "limit")); limit != nil {
			body.Set("limit", *limit)
		}
		call.post = true
		call.body = body
		call.path = "/aws/accounts/" + seg("account_id") + "/logs/insights?" + trimQuery([2]string{"region", "region"})
	case "aws_logs_get_insights":
		call.path = "/aws/accounts/" + seg("account_id") + "/logs/insights/" + seg("query_id") + "?" + trimQuery([2]string{"region", "region"})
	case "k8s_list_clusters":
		call.path = "/k8s/clusters"
	case "k8s_get_resources":
		call.path = "/k8s/clusters/" + seg("cluster_id") + "/resources?kind=" + seg("kind") + query([2]string{"ns", "namespace"}, [2]string{"label", "label"}, [2]string{"q", "q"})
	case "k8s_describe":
		call.path = "/k8s/clusters/" + seg("cluster_id") + "/resource?kind=" + seg("kind") + "&name=" + seg("name") + query([2]string{"ns", "namespace"})
	case "k8s_health":
		call.path = "/k8s/clusters/" + seg("cluster_id") + "/monitor/health?" + trimQuery([2]string{"window", "window"})
	case "k8s_pod_actions_list":
		call.path = "/k8s/clusters/" + seg("cluster_id") + "/pod-actions?" + trimQuery([2]string{"namespace", "namespace"}, [2]string{"workload_kind", "workload_kind"}, [2]string{"workload", "workload"})
	case "k8s_top":
		call.path = "/k8s/clusters/" + seg("cluster_id") + "/metrics?" + trimQuery([2]string{"ns", "namespace"})
	case "design_list":
		call.path = "/design/artifacts"
		if q := trimQuery([2]string{"workspace_id", "workspace_id"}, [2]string{"project_id", "project_id"}, [2]string{"studio", "studio"}, [2]string{"format", "format"}, [2]string{"status", "status"}, [2]string{"story_id", "story_id"}, [2]string{"limit", "limit"}, [2]string{"cursor", "cursor"}); q != "" {
			call.path += "?" + q
		}
	case "design_get":
		content := true
		if value, ok := serverValue(args, "include_content").(bool); ok {
			content = value
		}
		call.path = "/design/artifacts/" + seg("artifact_id") + fmt.Sprintf("?content=%t", content) + query([2]string{"version", "version"})
	case "design_links":
		dir := serverString(args, "dir")
		if dir == "" {
			dir = "both"
		}
		call.path = "/design/artifacts/" + seg("artifact_id") + "/links?dir=" + outward.Segment(dir)
	case "design_search":
		call.path = "/design/search?q=" + seg("query") + query([2]string{"workspace_id", "workspace_id"}, [2]string{"studio", "studio"}, [2]string{"format", "format"}, [2]string{"status", "status"}, [2]string{"story_id", "story_id"}, [2]string{"project_id", "project_id"}, [2]string{"limit", "limit"})
	default:
		return nil, fmt.Errorf("unknown feature read tool `%s`", name)
	}
	if err != nil {
		return nil, err
	}
	return call, nil
}
func toolsStrictJSONI64(value any) int64 {
	if n, ok := value.(json.Number); ok {
		if result, err := strconv.ParseInt(string(n), 10, 64); err == nil {
			return result
		}
	}
	return 0
}
