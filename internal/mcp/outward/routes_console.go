package outward

import (
	"otto/internal/core"
)

func strictI64(value any) *int64 {
	if _, ok := value.(string); ok {
		return nil
	}
	return I64Lenient(value)
}
func strictU64(value any) *uint64 {
	if _, ok := value.(string); ok {
		return nil
	}
	return U64Lenient(value)
}
func (b *routeBuilder) querySuffix(path string, pairs ...QueryPair) string {
	return path + "?" + OptQuery(b.args, pairs)
}
func (b *routeBuilder) extraQuery(path string, pairs ...QueryPair) string {
	if extra := OptQuery(b.args, pairs); extra != "" {
		path += "&" + extra
	}
	return path
}
func consoleRoute(tool string, args any) (SelfCall, error) {
	b := routeBuilder{args: args}
	switch tool {
	case "aws_list_accounts":
		return b.finish("GET", "/api/v1/aws/accounts", nil)
	case "aws_s3_list_buckets":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/aws/accounts/%s/s3/buckets", "account_id"), QueryPair{"region", "region"}), nil)
	case "aws_s3_list_objects":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/aws/accounts/%s/s3/buckets/%s/objects", "account_id", "bucket"), QueryPair{"prefix", "prefix"}, QueryPair{"token", "token"}, QueryPair{"max", "max"}, QueryPair{"region", "region"}), nil)
	case "aws_s3_preview":
		return b.finish("GET", b.extraQuery(b.path("/api/v1/aws/accounts/%s/s3/buckets/%s/preview?key=%s", "account_id", "bucket", "key"), QueryPair{"max_bytes", "max_bytes"}, QueryPair{"region", "region"}), nil)
	case "aws_sqs_list_queues":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/aws/accounts/%s/sqs/queues", "account_id"), QueryPair{"prefix", "prefix"}, QueryPair{"region", "region"}), nil)
	case "aws_sqs_peek":
		body := map[string]any{"url": b.required("url"), "visibility_timeout": int64(0)}
		if value := U64Lenient(objectValue(args, "max")); value != nil {
			number := *value
			if number < 1 {
				number = 1
			}
			if number > 10 {
				number = 10
			}
			body["max"] = number
		}
		return b.finish("POST", b.querySuffix(b.path("/api/v1/aws/accounts/%s/sqs/queues/peek", "account_id"), QueryPair{"region", "region"}), body)
	case "aws_sqs_send":
		url, content := b.required("url"), b.required("body")
		body := map[string]any{"url": url, "body": content}
		if value := U64Lenient(objectValue(args, "delay_seconds")); value != nil {
			body["delay_seconds"] = *value
		}
		b.strings(body, true, "group_id", "dedup_id")
		if value := objectValue(args, "message_attributes"); value != nil {
			if _, ok := objectMap(value); ok {
				body["message_attributes"] = cloneValue(value)
			}
		}
		return b.finish("POST", b.querySuffix(b.path("/api/v1/aws/accounts/%s/sqs/queues/send", "account_id"), QueryPair{"region", "region"}), body)
	case "aws_ec2_list_instances":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/aws/accounts/%s/ec2/instances", "account_id"), QueryPair{"region", "region"}, QueryPair{"state", "state"}, QueryPair{"q", "q"}), nil)
	case "aws_athena_list_tables":
		return b.finish("GET", b.extraQuery(b.path("/api/v1/aws/accounts/%s/athena/tables?database=%s", "account_id", "database"), QueryPair{"catalog", "catalog"}, QueryPair{"region", "region"}), nil)
	case "aws_athena_query":
		body := map[string]any{"sql": b.required("sql")}
		b.strings(body, true, "database", "workgroup", "output_location")
		return b.finish("POST", b.querySuffix(b.path("/api/v1/aws/accounts/%s/athena/query", "account_id"), QueryPair{"region", "region"}), body)
	case "aws_athena_get_query":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/aws/accounts/%s/athena/query/%s", "account_id", "query_execution_id"), QueryPair{"token", "token"}, QueryPair{"max", "max"}, QueryPair{"region", "region"}), nil)
	case "aws_eks_list_clusters":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/aws/accounts/%s/eks/clusters", "account_id"), QueryPair{"region", "region"}), nil)
	case "aws_logs_list_groups":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/aws/accounts/%s/logs/groups", "account_id"), QueryPair{"prefix", "prefix"}, QueryPair{"token", "token"}, QueryPair{"max", "max"}, QueryPair{"region", "region"}), nil)
	case "aws_logs_filter":
		return b.finish("GET", b.extraQuery(b.path("/api/v1/aws/accounts/%s/logs/events?group=%s", "account_id", "group"), QueryPair{"pattern", "pattern"}, QueryPair{"streams", "streams"}, QueryPair{"start", "start"}, QueryPair{"end", "end"}, QueryPair{"token", "token"}, QueryPair{"max", "max"}, QueryPair{"region", "region"}), nil)
	case "aws_logs_insights":
		groups, present := b.value("groups")
		if !present {
			groups = []any{}
		}
		query := b.required("query")
		start, end := int64(0), int64(0)
		if value := strictI64(objectValue(args, "start")); value != nil {
			start = *value
		}
		if value := strictI64(objectValue(args, "end")); value != nil {
			end = *value
		}
		body := map[string]any{"groups": cloneValue(groups), "query": query, "start": start, "end": end}
		if value := strictU64(objectValue(args, "limit")); value != nil {
			body["limit"] = *value
		}
		return b.finish("POST", b.querySuffix(b.path("/api/v1/aws/accounts/%s/logs/insights", "account_id"), QueryPair{"region", "region"}), body)
	case "aws_logs_get_insights":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/aws/accounts/%s/logs/insights/%s", "account_id", "query_id"), QueryPair{"region", "region"}), nil)
	case "k8s_list_clusters":
		return b.finish("GET", "/api/v1/k8s/clusters", nil)
	case "k8s_get_resources":
		return b.finish("GET", b.extraQuery(b.path("/api/v1/k8s/clusters/%s/resources?kind=%s", "cluster_id", "kind"), QueryPair{"ns", "namespace"}, QueryPair{"label", "label"}, QueryPair{"q", "q"}), nil)
	case "k8s_describe":
		path := b.path("/api/v1/k8s/clusters/%s/resource?kind=%s&name=%s", "cluster_id", "kind", "name")
		if namespace, ok := b.text("namespace"); ok && namespace != "" {
			path += "&ns=" + Segment(namespace)
		}
		return b.finish("GET", path, nil)
	case "k8s_logs":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/k8s/clusters/%s/pods/%s/%s/logs", "cluster_id", "namespace", "pod"), QueryPair{"container", "container"}, QueryPair{"tail", "tail"}, QueryPair{"since", "since"}, QueryPair{"previous", "previous"}, QueryPair{"timestamps", "timestamps"}), nil)
	case "k8s_top":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/k8s/clusters/%s/metrics", "cluster_id"), QueryPair{"ns", "namespace"}), nil)
	case "k8s_health":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/k8s/clusters/%s/monitor/health", "cluster_id"), QueryPair{"window", "window"}), nil)
	case "k8s_action":
		path := b.path("/api/v1/k8s/clusters/%s/actions", "cluster_id")
		body := map[string]any{}
		for _, key := range []string{"action", "kind", "namespace", "name"} {
			target := key
			if key == "namespace" {
				target = "ns"
			}
			body[target] = b.required(key)
		}
		params, present := b.value("params")
		if !present {
			params = map[string]any{}
		}
		body["params"] = cloneValue(params)
		return b.finish("POST", path, body)
	case "k8s_pod_actions_list":
		return b.finish("GET", b.querySuffix(b.path("/api/v1/k8s/clusters/%s/pod-actions", "cluster_id"), QueryPair{"namespace", "namespace"}, QueryPair{"workload_kind", "workload_kind"}, QueryPair{"workload", "workload"}), nil)
	case "k8s_pod_http":
		namespace := b.required("namespace")
		var port uint64
		if value := U64Lenient(objectValue(args, "port")); value != nil {
			port = *value
		} else if b.err == nil {
			b.err = core.Error{Kind: core.Invalid, Detail: "missing argument 'port'"}
		}
		method, path := b.required("method"), b.required("path")
		body := map[string]any{"namespace": namespace, "port": port, "method": method, "path": path}
		b.nonNull(body, "pod", "workload", "headers", "body", "timeout_ms", "max_concurrency", "confirm_name")
		return b.finish("POST", b.path("/api/v1/k8s/clusters/%s/pod-http", "cluster_id"), body)
	default:
		return SelfCall{}, unknownTool(tool)
	}
}
