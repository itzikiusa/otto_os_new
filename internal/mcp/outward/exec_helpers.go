package outward

import (
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"slices"
	"strconv"
	"strings"
	"time"
)

const QueryDBMaxRows uint64 = 200
const QueryDBTimeoutMS uint64 = 60000
const MaxErrorMessageChars = 4000
const MaxTextChars = 256 * 1024

var multiRequestWrites = []string{"merge_pr", "create_pr", "create_issue", "create_confluence_page", "update_confluence_page", "comment_confluence_page"}
var upsertPreserved = []string{"collection_id", "headers", "query", "body_mode", "body", "ssh_connection_id"}

func objectLookup(args any, key string) (any, bool) {
	if object, ok := args.(*orderedjson.Object); ok {
		return object.Get(key)
	}
	object, _ := args.(map[string]any)
	v, ok := object[key]
	return v, ok
}
func objectValue(args any, key string) any { v, _ := objectLookup(args, key); return v }
func U64Lenient(value any) *uint64 {
	var number uint64
	switch v := value.(type) {
	case json.Number:
		n, err := strconv.ParseUint(string(v), 10, 64)
		if err != nil {
			return nil
		}
		number = n
	case string:
		text := strings.TrimSpace(v)
		if strings.HasPrefix(text, "+") {
			text = text[1:]
		}
		n, err := strconv.ParseUint(text, 10, 64)
		if err != nil {
			return nil
		}
		number = n
	case uint64:
		number = v
	case int64:
		if v < 0 {
			return nil
		}
		number = uint64(v)
	case int:
		if v < 0 {
			return nil
		}
		number = uint64(v)
	default:
		return nil
	}
	return &number
}
func CallTimeout(tool string, args any) time.Duration {
	seconds := int64(30)
	switch tool {
	case "api_execute":
		ms := uint64(30000)
		if n := U64Lenient(objectValue(args, "timeout_ms")); n != nil {
			ms = *n
		}
		if ms > 60000 {
			ms = 60000
		}
		seconds = int64(ms/1000 + 15)
	case "api_run_automation":
		seconds = 180
	case "query_db", "k8s_logs", "k8s_action", "aws_athena_query", "aws_athena_get_query":
		seconds = 75
	case "k8s_pod_http", "merge_pr", "create_confluence_page", "update_confluence_page", "comment_confluence_page":
		seconds = 90
	case "consume_broker_messages", "run_workflow", "start_pr_review", "open_session", "create_pr":
		seconds = 60
	case "create_issue":
		seconds = 120
	}
	return time.Duration(seconds) * time.Second
}
func TimeoutError(tool string, args any, budget time.Duration) string {
	base := fmt.Sprintf("self-call: timed out after %ds", int64(budget/time.Second))
	if !slices.Contains(multiRequestWrites, tool) {
		return base
	}
	text := func(key string) string {
		if value, ok := objectValue(args, key).(string); ok {
			return value
		}
		return "?"
	}
	target := "page " + text("page_id")
	switch tool {
	case "merge_pr":
		var n int64
		if value := I64Lenient(objectValue(args, "number")); value != nil {
			n = *value
		}
		target = fmt.Sprintf("PR #%d in repo %s", n, text("repo_id"))
	case "create_pr":
		target = fmt.Sprintf("a PR %s → %s in repo %s", text("source_branch"), text("target_branch"), text("repo_id"))
	case "create_issue":
		target = fmt.Sprintf("issue \"%s\" in project %s", text("summary"), text("project_key"))
	case "create_confluence_page":
		target = fmt.Sprintf("page \"%s\" in space %s", text("title"), text("space_key"))
	}
	return fmt.Sprintf("%s, but the %s for %s may already have completed upstream. Check it (get/search it) before retrying — a retry can create a duplicate.", base, tool, target)
}

// Values are owned acyclic JSON trees, as serde_json::Value is. Copy in
// memory rather than serializing through an unrelated parser depth boundary.
func cloneValue(value any) any {
	switch v := value.(type) {
	case *orderedjson.Object:
		return orderedjson.Clone(v)
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = cloneValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item)
		}
		return out
	default:
		return value
	}
}
func MergeStoredRequest(args, stored any) any {
	out := cloneValue(args)
	if _, ok := objectMap(out); !ok {
		return out
	}
	for _, key := range upsertPreserved {
		if _, present := objectLookup(out, key); !present {
			if value, present := objectLookup(stored, key); present && value != nil {
				setObject(out, key, cloneValue(value))
			}
		}
	}
	return out
}

func ArgString(args any, key string) (string, error) {
	value, ok := objectValue(args, key).(string)
	if !ok || value == "" {
		return "", core.Error{Kind: core.Invalid, Detail: "missing required string argument '" + key + "'"}
	}
	return value, nil
}
func ArgStringAllowEmpty(args any, key string) (string, error) {
	value, ok := objectValue(args, key).(string)
	if !ok {
		return "", core.Error{Kind: core.Invalid, Detail: "missing required string argument '" + key + "'"}
	}
	return value, nil
}
func ArgI64(args any, key string) (int64, error) {
	if number := I64Lenient(objectValue(args, key)); number != nil {
		return *number, nil
	}
	return 0, core.Error{Kind: core.Invalid, Detail: "missing required integer argument '" + key + "'"}
}
func Segment(value string) string {
	if value != "" && strings.Trim(value, ".") == "" {
		return strings.Repeat("%252E", len(value))
	}
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || strings.ContainsRune("-_.~", rune(b)) {
			out.WriteByte(b)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[b>>4])
			out.WriteByte(hex[b&15])
		}
	}
	return out.String()
}

type QueryPair struct{ Key, Argument string }

func OptQuery(args any, pairs []QueryPair) string {
	parts := []string{}
	for _, pair := range pairs {
		value := objectValue(args, pair.Argument)
		switch v := value.(type) {
		case string:
			if v != "" {
				parts = append(parts, pair.Key+"="+Segment(v))
			}
		case bool:
			parts = append(parts, pair.Key+"="+strconv.FormatBool(v))
		case json.Number, int64, int, uint64, float64:
			raw, err := valuejson.Marshal(v)
			if err == nil {
				parts = append(parts, pair.Key+"="+string(raw))
			}
		}
	}
	return strings.Join(parts, "&")
}
func UIErrorEnvelope(code, message string) map[string]any {
	return map[string]any{"decision": "error", "executed": !slices.Contains([]string{"pending_grant", "no_ui_client", "invalid_args", "forbidden", "not_found"}, code), "is_error": true, "code": code, "reason": message, "content": map[string]any{"error": message, "code": code}}
}
func SelfCallError(status int, body string) string {
	reason := http.StatusText(status)
	if reason == "" {
		reason = "<unknown status code>"
	}
	prefix := fmt.Sprintf("%d %s: ", status, reason)
	value, err := valuejson.Decode([]byte(body))
	if err == nil {
		if object, ok := value.(map[string]any); ok {
			message, present := object["message"]
			if !present {
				message = object["error"]
			}
			if text, ok := message.(string); ok {
				runes := []rune(text)
				if len(runes) > MaxErrorMessageChars {
					runes = runes[:MaxErrorMessageChars]
				}
				return prefix + string(runes)
			}
		}
	}
	runes := []rune(body)
	if len(runes) > 400 {
		runes = runes[:400]
	}
	return prefix + string(runes)
}
func ParseSelfOK(body string) any {
	if strings.TrimSpace(body) == "" {
		return map[string]any{"ok": true}
	}
	value, err := valuejson.DecodeOrdered([]byte(body))
	if err != nil {
		return nil
	}
	return value
}

func objectMap(value any) (map[string]any, bool) {
	if o, ok := value.(*orderedjson.Object); ok {
		m := make(map[string]any, o.Len())
		o.Range(func(k string, v any) bool { m[k] = v; return true })
		return m, true
	}
	m, ok := value.(map[string]any)
	return m, ok
}
func removeObject(value any, key string) {
	if o, ok := value.(*orderedjson.Object); ok {
		o.Remove(key)
	} else if m, ok := value.(map[string]any); ok {
		delete(m, key)
	}
}
func setObject(value any, key string, item any) {
	if o, ok := value.(*orderedjson.Object); ok {
		o.Set(key, item)
	} else if m, ok := value.(map[string]any); ok {
		m[key] = item
	}
}
func rangeObject(value any, visit func(string, any) bool) {
	if o, ok := value.(*orderedjson.Object); ok {
		o.Range(visit)
		return
	}
	if m, ok := value.(map[string]any); ok {
		for _, key := range sortedKeys(m) {
			if !visit(key, m[key]) {
				return
			}
		}
	}
}
