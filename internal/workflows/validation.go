package workflows

import (
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strings"
)

type Issue struct {
	NodeID  *string `json:"node_id,omitempty"`
	EdgeID  *string `json:"edge_id,omitempty"`
	Field   string  `json:"field"`
	Message string  `json:"message"`
	Class   string  `json:"class,omitempty"`
}

func issueNode(id string, field, message string) Issue {
	return Issue{NodeID: &id, Field: field, Message: message}
}
func Validate(g Graph) []Issue {
	issues := []Issue{}
	if len(g.Nodes) == 0 {
		issues = append(issues, Issue{Field: "nodes", Message: "Add at least one step before running."})
	}
	ids := map[string]bool{}
	for _, n := range g.Nodes {
		if strings.TrimSpace(n.ID) == "" || ids[n.ID] {
			issues = append(issues, issueNode(n.ID, "id", "Step IDs must be nonempty and unique."))
		} else {
			ids[n.ID] = true
		}
		validateNode(n, n.ID, 0, &issues)
	}
	edgeIDs := map[string]bool{}
	degree := map[string]int{}
	for id := range ids {
		degree[id] = 0
	}
	for _, e := range g.Edges {
		message := ""
		if strings.TrimSpace(e.ID) == "" || edgeIDs[e.ID] {
			message = "Edge IDs must be nonempty and unique."
		} else {
			edgeIDs[e.ID] = true
			if !ids[e.Source] || !ids[e.Target] {
				message = "Reconnect or remove this edge: its source or target step is missing."
			} else if e.Condition != nil {
				if err := expr.Validate(*e.Condition); err != nil {
					message = "Invalid branch expression: " + err.Error()
				}
			}
		}
		if message != "" {
			id := e.ID
			issues = append(issues, Issue{EdgeID: &id, Field: "edge", Message: message})
		}
		if ids[e.Source] {
			if _, ok := degree[e.Target]; ok {
				degree[e.Target]++
			}
		}
	}
	queue := []string{}
	for id, n := range degree {
		if n == 0 {
			queue = append(queue, id)
		}
	}
	visited := 0
	for len(queue) > 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		visited++
		for _, e := range g.Edges {
			if e.Source == id {
				if d, ok := degree[e.Target]; ok {
					d = max(d-1, 0)
					degree[e.Target] = d
					if d == 0 {
						queue = append(queue, e.Target)
					}
				}
			}
		}
	}
	if visited < len(ids) {
		for id, n := range degree {
			if n > 0 {
				issues = append(issues, issueNode(id, "edges", "This step belongs to or follows a cycle. Use a bounded Loop step instead."))
			}
		}
	}
	return issues
}
func validateNode(n Node, root string, depth int, issues *[]Issue) {
	add := func(field, message string) { *issues = append(*issues, issueNode(root, field, message)) }
	if n.Kind == "check" {
		if depth != 1 {
			add("kind", "Expr Check is supported only inside a loop.")
		} else if _, err := parseExprCheck(n.Params); err != nil {
			add("criteria", err.Error())
		}
		return
	}
	if !KnownKind(n.Kind) {
		add("kind", fmt.Sprintf("Unsupported step kind '%s'.", n.Kind))
	}
	var params map[string]json.RawMessage
	_ = json.Unmarshal(n.Params, &params)
	required := []string{}
	switch n.Kind {
	case "http_request", "api_run":
		required = []string{"url"}
	case "db_query":
		required = []string{"connection_id", "statement"}
	case "broker_peek":
		required = []string{"cluster_id", "topic"}
	case "swarm_task":
		required = []string{"swarm_id", "project_id"}
	}
	for _, key := range required {
		var s string
		_ = json.Unmarshal(params[key], &s)
		if strings.TrimSpace(s) == "" {
			add(key, fmt.Sprintf("%s: set %s before running.", n.Name, key))
		}
	}
	key := ""
	switch n.Kind {
	case "condition":
		key = "expr"
	case "loop":
		key = "until"
	}
	if key != "" {
		var s string
		_ = json.Unmarshal(params[key], &s)
		if strings.TrimSpace(s) != "" {
			if e := expr.Validate(s); e != nil {
				add(key, fmt.Sprintf("Invalid %s expression: %s", key, e))
			}
		}
	}
	if n.Kind != "loop" {
		return
	}
	if depth >= 1 {
		add("steps", "Nested loops are not supported; place this loop beside its parent.")
		return
	}
	var steps []json.RawMessage
	if json.Unmarshal(params["steps"], &steps) != nil || len(steps) == 0 {
		add("steps", "Add at least one inner step to the loop.")
		return
	}
	hasExprCheck := false
	for i, raw := range steps {
		value, e := orderedjson.Decode(raw)
		if e != nil {
			panic("validated workflow inner value: " + e.Error())
		}
		if object, ok := value.(*orderedjson.Object); ok {
			object.Set("id", fmt.Sprintf("%s#%d", n.ID, i))
		}
		// serde_json::from_value reports data errors without a JSON location.
		if _, failure := serdejson.ParseContentValue(value, nodeSchema); failure != nil {
			add("steps", fmt.Sprintf("Inner step %d is invalid: %s", i+1, failure.Message))
			continue
		}
		encoded, e := orderedjson.Marshal(value)
		if e != nil {
			panic(e)
		}
		inner, failure := ParseNode(encoded)
		if failure != nil {
			panic("validated workflow inner node: " + failure.Error())
		}
		hasExprCheck = hasExprCheck || inner.Kind == "check"
		validateNode(inner, root, depth+1, issues)
	}
	if hasExprCheck {
		if err := exprCheckLoopOptions(params); err != nil {
			add("steps", err.Error())
		}
	}
}

// SaveIssues checks references that must stay intact when a draft is saved.
func SaveIssues(g Graph) []Issue {
	ids := make(map[string]bool, len(g.Nodes))
	for _, n := range g.Nodes {
		ids[n.ID] = true
	}
	var issues []Issue
	for _, n := range g.Nodes {
		if n.Kind != "agent_prompt" {
			continue
		}
		var params struct {
			ContinueFrom string `json:"continue_from"`
		}
		if json.Unmarshal(n.Params, &params) != nil {
			continue
		}
		from := strings.TrimSpace(params.ContinueFrom)
		if from != "" && !ids[from] {
			issue := issueNode(n.ID, "continue_from", fmt.Sprintf("continue_from names a step that does not exist: '%s'.", from))
			issue.Class = "save"
			issues = append(issues, issue)
		}
	}
	return issues
}

func EnsureSavable(g Graph) error {
	return invalidIssues(SaveIssues(g))
}

func EnsureValid(g Graph) error {
	return invalidIssues(Validate(g))
}

func invalidIssues(issues []Issue) error {
	if len(issues) == 0 {
		return nil
	}
	lines := []string{}
	for _, issue := range issues {
		id := "graph"
		if issue.NodeID != nil {
			id = *issue.NodeID
		} else if issue.EdgeID != nil {
			id = *issue.EdgeID
		}
		lines = append(lines, id+": "+issue.Message)
	}
	return core.Error{Kind: core.Invalid, Detail: strings.Join(lines, "\n")}
}
