// Package plan distills native EXPLAIN results into the source UI plan tree.
// It does not execute EXPLAIN or infer a statement's safety.
package plan

import (
	"bytes"
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"sort"
	"strconv"
	"strings"
)

func op(s string) model.PlanNode {
	return model.PlanNode{Op: s, Warnings: []string{}, Children: []model.PlanNode{}}
}
func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func field(v any, k string) any   { return object(v)[k] }
func str(v any) string            { s, _ := v.(string); return s }
func text(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}
func first(v any, keys ...string) any {
	m := object(v)
	for _, k := range keys {
		if x, ok := m[k]; ok {
			return x
		}
	}
	return nil
}
func short(s string) string {
	r := []rune(s)
	if len(r) > 160 {
		return string(r[:159]) + "…"
	}
	return s
}
func shortText(v any) *string {
	if s, ok := v.(string); ok {
		s = short(s)
		return &s
	}
	return nil
}
func number(v any) *float64 {
	var n float64
	switch x := v.(type) {
	case float64:
		n = x
	case float32:
		n = float64(x)
	case json.Number:
		var e error
		n, e = strconv.ParseFloat(string(x), 64)
		if e != nil {
			return nil
		}
	case int:
		n = float64(x)
	case int64:
		n = float64(x)
	case uint64:
		n = float64(x)
	default:
		return nil
	}
	return &n
}
func children(v any) []any { a, _ := v.([]any); return a }
func sortedValues(v map[string]any) []any {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	a := make([]any, 0, len(keys))
	for _, k := range keys {
		a = append(a, v[k])
	}
	return a
}
func flag(v any, key string) bool {
	switch x := v.(type) {
	case map[string]any:
		if x[key] == true {
			return true
		}
		for _, v := range x {
			if flag(v, key) {
				return true
			}
		}
	case []any:
		for _, v := range x {
			if flag(v, key) {
				return true
			}
		}
	}
	return false
}
func FromMySQLJSON(v any) model.PlanNode {
	r := op("query_block")
	if flag(v, "using_filesort") {
		r.Warnings = append(r.Warnings, "Using filesort")
	}
	if flag(v, "using_temporary_table") {
		r.Warnings = append(r.Warnings, "Using temporary")
	}
	qb, ok := object(v)["query_block"]
	if !ok {
		qb = v
	}
	collectMySQL(qb, &r.Children)
	return r
}
func collectMySQL(v any, out *[]model.PlanNode) {
	switch x := v.(type) {
	case map[string]any:
		if name, ok := x["table_name"].(string); ok {
			access, operation := str(x["access_type"]), str(x["operation"])
			label := access
			if label == "" {
				label = operation
			}
			if label == "" {
				label = "table"
			}
			n := op(label)
			n.Object = &name
			n.EstRows = number(first(v, "rows_produced_per_join", "rows_examined_per_scan", "estimated_rows"))
			n.Detail = shortText(first(v, "attached_condition", "condition"))
			if n.Detail == nil {
				if key, ok := x["key"].(string); ok {
					d := "key: " + key
					n.Detail = &d
				}
			}
			if strings.EqualFold(access, "ALL") || strings.EqualFold(access, "table") || strings.HasPrefix(strings.ToLower(operation), "table scan") {
				n.Warnings = append(n.Warnings, "full table scan")
			}
			*out = append(*out, n)
		}
		for _, v := range sortedValues(x) {
			collectMySQL(v, out)
		}
	case []any:
		for _, v := range x {
			collectMySQL(v, out)
		}
	}
}
func unwrapPlan(v any) any {
	if a, ok := v.([]any); ok && len(a) > 0 {
		if p, ok := object(a[0])["Plan"]; ok {
			return p
		}
	}
	if p, ok := object(v)["Plan"]; ok {
		return p
	}
	return v
}
func FromPGJSON(v any) model.PlanNode { return pg(unwrapPlan(v)) }
func pg(v any) model.PlanNode {
	label := str(field(v, "Node Type"))
	if label == "" {
		label = "Plan"
	}
	n := op(label)
	n.Object = text(first(v, "Relation Name", "Index Name"))
	n.EstRows = number(field(v, "Plan Rows"))
	n.Detail = shortText(first(v, "Index Cond", "Filter", "Hash Cond", "Join Type"))
	if strings.EqualFold(label, "Seq Scan") {
		n.Warnings = append(n.Warnings, "sequential scan (full table)")
	}
	for _, c := range children(field(v, "Plans")) {
		n.Children = append(n.Children, pg(c))
	}
	return n
}
func FromClickHouseJSON(v any) model.PlanNode { return ch(unwrapPlan(v)) }
func ch(v any) model.PlanNode {
	label := str(field(v, "Node Type"))
	if label == "" {
		label = "Plan"
	}
	n := op(label)
	n.Object = text(field(v, "Description"))
	for _, c := range children(field(v, "Plans")) {
		n.Children = append(n.Children, ch(c))
	}
	return n
}
func FromClickHouseText(lines []string) model.PlanNode {
	r := op("EXPLAIN")
	for _, line := range lines {
		if t := strings.TrimSpace(line); t != "" {
			r.Children = append(r.Children, op(t))
		}
	}
	return r
}
func FromMongoQueryPlanner(v any) model.PlanNode {
	if p, ok := object(field(v, "queryPlanner"))["winningPlan"]; ok {
		v = p
	}
	if p, ok := object(v)["queryPlan"]; ok {
		v = p
	}
	return mongo(v)
}
func mongo(v any) model.PlanNode {
	label := str(field(v, "stage"))
	if label == "" {
		label = "stage"
	}
	n := op(label)
	n.Object = text(field(v, "indexName"))
	if n.Object == nil {
		p, ok := object(v)["keyPattern"]
		if !ok {
			p, ok = object(v)["filter"]
		}
		if ok {
			var b bytes.Buffer
			e := json.NewEncoder(&b)
			e.SetEscapeHTML(false)
			if e.Encode(p) == nil {
				d := short(strings.TrimSuffix(b.String(), "\n"))
				n.Detail = &d
			}
		}
	}
	if strings.EqualFold(label, "COLLSCAN") {
		n.Warnings = append(n.Warnings, "collection scan (COLLSCAN)")
	}
	if p, ok := object(v)["inputStage"]; ok {
		n.Children = append(n.Children, mongo(p))
	}
	for _, p := range children(field(v, "inputStages")) {
		n.Children = append(n.Children, mongo(p))
	}
	return n
}
