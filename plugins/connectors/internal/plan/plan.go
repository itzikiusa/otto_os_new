// Package plan normalizes database engines' native EXPLAIN output.
package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

type queryPlan struct {
	Engine string          `json:"engine"`
	Root   node            `json:"root"`
	Raw    json.RawMessage `json:"raw"`
}

type node struct {
	Op       string   `json:"op"`
	Object   *string  `json:"object,omitempty"`
	Detail   *string  `json:"detail,omitempty"`
	EstRows  *float64 `json:"est_rows,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Children []node   `json:"children,omitempty"`
}

// Handle accepts native JSON for each engine. ClickHouse text accepts exact
// line arrays (as returned by the driver), or a newline-delimited string.
func Handle(input json.RawMessage) (any, error) {
	req := struct {
		Engine string          `json:"engine"`
		Format string          `json:"format"`
		Plan   json.RawMessage `json:"plan"`
	}{Format: "json"}
	if err := json.Unmarshal(input, &req); err != nil {
		return nil, fmt.Errorf("decode query plan request: %w", err)
	}
	if len(req.Plan) == 0 {
		return nil, errors.New("missing native query plan")
	}

	switch req.Format {
	case "text":
		if req.Engine != "clickhouse" {
			return nil, errors.New("text query plans are supported only for ClickHouse")
		}
		return normalizeClickHouseText(req.Plan)
	case "json":
	default:
		return nil, fmt.Errorf("unsupported query plan format %q", req.Format)
	}

	var normalize func(value) node
	switch req.Engine {
	case "mysql":
		normalize = mysqlPlan
	case "postgres":
		normalize = postgresPlan
	case "clickhouse":
		normalize = clickHousePlan
	case "mongodb":
		normalize = mongoPlan
	default:
		return nil, fmt.Errorf("unsupported query plan engine %q", req.Engine)
	}

	d := json.NewDecoder(bytes.NewReader(req.Plan))
	d.UseNumber()
	raw, err := decodeValue(d, req.Plan)
	if err != nil {
		return nil, fmt.Errorf("decode native query plan: %w", err)
	}
	return queryPlan{Engine: req.Engine, Root: normalize(raw), Raw: req.Plan}, nil
}

func normalizeClickHouseText(raw json.RawMessage) (queryPlan, error) {
	var lines []string
	switch raw[0] {
	case '"':
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return queryPlan{}, err
		}
		lines = strings.Split(text, "\n")
		var err error
		raw, err = json.Marshal(lines)
		if err != nil {
			return queryPlan{}, err
		}
	case '[':
		var items []*string
		if err := json.Unmarshal(raw, &items); err != nil {
			return queryPlan{}, fmt.Errorf("decode ClickHouse text lines: %w", err)
		}
		lines = make([]string, 0, len(items))
		for _, line := range items {
			if line == nil {
				return queryPlan{}, errors.New("ClickHouse text query plan lines must be strings")
			}
			lines = append(lines, *line)
		}
	default:
		return queryPlan{}, errors.New("expected a ClickHouse text query plan string or array of strings")
	}

	root := node{Op: "EXPLAIN"}
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			root.Children = append(root.Children, node{Op: line})
		}
	}
	return queryPlan{Engine: "clickhouse", Root: root, Raw: raw}, nil
}

func mysqlPlan(v value) node {
	root := node{Op: "query_block"}
	if v.hasFlag("using_filesort") {
		root.Warnings = append(root.Warnings, "Using filesort")
	}
	if v.hasFlag("using_temporary_table") {
		root.Warnings = append(root.Warnings, "Using temporary")
	}
	collectMySQLTables(v.get("query_block").orElse(v), &root.Children)
	return root
}

func collectMySQLTables(v value, tables *[]node) {
	if name := v.get("table_name").text(); name != nil {
		access := v.get("access_type").textOr("")
		operation := v.get("operation").textOr("")
		op := access
		if op == "" {
			op = operation
		}
		if op == "" {
			op = "table"
		}
		entry := node{
			Op:      op,
			Object:  name,
			EstRows: v.get("rows_produced_per_join", "rows_examined_per_scan", "estimated_rows").number(),
			Detail:  shortText(v.get("attached_condition", "condition").text()),
		}
		if entry.Detail == nil {
			if key := v.get("key").text(); key != nil {
				detail := "key: " + *key
				entry.Detail = &detail
			}
		}
		const tableScan = "table scan"
		if asciiEqualFold(access, "all") || asciiEqualFold(access, "table") ||
			(len(operation) >= len(tableScan) && asciiEqualFold(operation[:len(tableScan)], tableScan)) {
			entry.Warnings = []string{"full table scan"}
		}
		*tables = append(*tables, entry)
	}

	for _, field := range v.fields {
		collectMySQLTables(field.value, tables)
	}
	for _, item := range v.items {
		collectMySQLTables(item, tables)
	}
}

func postgresPlan(v value) node {
	return postgresNode(unwrapPlan(v))
}

func postgresNode(v value) node {
	n := node{
		Op:      v.get("Node Type").textOr("Plan"),
		Object:  v.get("Relation Name", "Index Name").text(),
		EstRows: v.get("Plan Rows").number(),
		Detail:  shortText(v.get("Index Cond", "Filter", "Hash Cond", "Join Type").text()),
	}
	if asciiEqualFold(n.Op, "seq scan") {
		n.Warnings = []string{"sequential scan (full table)"}
	}
	for _, child := range v.get("Plans").items {
		n.Children = append(n.Children, postgresNode(child))
	}
	return n
}

func clickHousePlan(v value) node {
	return clickHouseNode(unwrapPlan(v))
}

func clickHouseNode(v value) node {
	n := node{Op: v.get("Node Type").textOr("Plan"), Object: v.get("Description").text()}
	for _, child := range v.get("Plans").items {
		n.Children = append(n.Children, clickHouseNode(child))
	}
	return n
}

func unwrapPlan(v value) value {
	if len(v.items) > 0 {
		if plan := v.items[0].get("Plan"); plan.raw != nil {
			return plan
		}
	}
	return v.get("Plan").orElse(v)
}

func mongoPlan(v value) node {
	winningPlan := v.get("queryPlanner").get("winningPlan").orElse(v)
	return mongoStage(winningPlan.get("queryPlan").orElse(winningPlan))
}

func mongoStage(v value) node {
	n := node{Op: v.get("stage").textOr("stage"), Object: v.get("indexName").text()}
	if n.Object == nil {
		if source := v.get("keyPattern", "filter"); source.raw != nil {
			var compact bytes.Buffer
			// decodeValue reads valid JSON, so Compact only strips whitespace.
			_ = json.Compact(&compact, source.raw)
			detail := compact.String()
			n.Detail = shortText(&detail)
		}
	}
	if asciiEqualFold(n.Op, "collscan") {
		n.Warnings = []string{"collection scan (COLLSCAN)"}
	}
	if child := v.get("inputStage"); child.raw != nil {
		n.Children = append(n.Children, mongoStage(child))
	}
	for _, child := range v.get("inputStages").items {
		n.Children = append(n.Children, mongoStage(child))
	}
	return n
}

func shortText(text *string) *string {
	const maxCharacters = 160
	if text == nil || utf8.RuneCountInString(*text) <= maxCharacters {
		return text
	}
	remaining := maxCharacters - 1
	for offset := range *text {
		if remaining == 0 {
			short := (*text)[:offset] + "…"
			return &short
		}
		remaining--
	}
	return text
}

// lower is an ASCII operation label written in lowercase.
func asciiEqualFold(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}
