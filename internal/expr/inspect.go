package expr

import (
	"encoding/json"
	"math"
	"strings"
)

// Inspection reports the deterministic boolean result and the JSON paths a
// rule references. It shares the existing parser and evaluator with EvalBool.
type Inspection struct {
	Met        bool
	Paths      []InspectedPath
	Comparison *InspectedComparison
}

type InspectedPath struct {
	Name  string
	Value any
}

type InspectedComparison struct {
	Value, Target float64
	Floor         bool
}

func InspectBool(source string, context json.RawMessage) Inspection {
	tree, err := parse(source)
	if err != nil {
		return Inspection{}
	}
	data, err := decode(context)
	if err != nil {
		return Inspection{}
	}
	value, err := evaluate(tree, data)
	result := Inspection{Met: err == nil && truthy(value)}
	seen := make(map[string]bool)
	var visit func(*ast)
	visit = func(node *ast) {
		if node == nil {
			return
		}
		if node.kind == "path" {
			var path strings.Builder
			for i, segment := range node.segments {
				if segment.key != nil {
					if i > 0 {
						path.WriteByte('.')
					}
					path.WriteString(*segment.key)
					continue
				}
				index, err := evaluate(segment.index, data)
				if err != nil {
					index = "?"
				}
				path.WriteByte('[')
				path.WriteString(stringify(index))
				path.WriteByte(']')
			}
			name := path.String()
			if !seen[name] {
				seen[name] = true
				value, err := evaluate(node, data)
				if err != nil {
					value = nil
				}
				result.Paths = append(result.Paths, InspectedPath{Name: name, Value: value})
			}
			for _, segment := range node.segments {
				visit(segment.index)
			}
		}
		if node.kind == "binary" && result.Comparison == nil {
			result.Comparison = inspectComparison(node, data)
		}
		visit(node.left)
		visit(node.right)
		for _, arg := range node.args {
			visit(arg)
		}
	}
	visit(tree)
	return result
}

func inspectComparison(node *ast, context any) *InspectedComparison {
	switch node.op {
	case ">=", ">", "<=", "<", "==":
	default:
		return nil
	}
	lhs, rhs := node.left, node.right
	floor := node.op == ">=" || node.op == ">"
	if rhs.kind == "path" {
		lhs, rhs = rhs, lhs
		floor = node.op == "<=" || node.op == "<"
	}
	if lhs.kind != "path" ||
		(rhs.kind != "literal" && !(rhs.kind == "unary" && rhs.op == "-" && rhs.left.kind == "literal")) {
		return nil
	}
	value, leftErr := evaluate(lhs, context)
	target, rightErr := evaluate(rhs, context)
	v, vok := asFloat(value)
	t, tok := asFloat(target)
	if leftErr != nil || rightErr != nil || !vok || !tok ||
		math.IsNaN(v) || math.IsInf(v, 0) || math.IsNaN(t) || math.IsInf(t, 0) {
		return nil
	}
	return &InspectedComparison{Value: v, Target: t, Floor: floor}
}
