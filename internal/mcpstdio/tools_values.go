package mcpstdio

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"otto/internal/redact"
)

const toolsMaxRows = 500

func toolsFinalize(value any) (any, *int64) {
	maxSeen := 0
	var capValue func(any) any
	capValue = func(value any) any {
		switch v := value.(type) {
		case []any:
			n := len(v)
			if n > maxSeen {
				maxSeen = n
			}
			take := n
			if take > toolsMaxRows {
				take = toolsMaxRows
			}
			out := make([]any, 0, take+1)
			for _, item := range v[:take] {
				out = append(out, capValue(item))
			}
			if n > toolsMaxRows {
				out = append(out, fmt.Sprintf("[otto: truncated — %d items, showing first %d]", n, toolsMaxRows))
			}
			return out
		case *orderedjson.Object:
			out := orderedjson.New()
			v.Range(func(key string, value any) bool { out.Set(key, capValue(value)); return true })
			return out
		default:
			return v
		}
	}
	capped := capValue(value)
	rows := int64(maxSeen)
	return redact.RedactJSON(capped).Value, &rows
}
func toolsArgString(args any, key string) (string, error) {
	value, ok := serverValue(args, key).(string)
	if !ok || value == "" {
		return "", fmt.Errorf("missing required string argument `%s`", key)
	}
	return value, nil
}
func toolsArgU64(args any, key string) (uint64, error) {
	value, present := serverField(args, key)
	if !present {
		return 0, fmt.Errorf("missing required integer argument `%s`", key)
	}
	invalid := func() (uint64, error) { return 0, fmt.Errorf("argument `%s` must be a non-negative integer", key) }
	switch v := value.(type) {
	case json.Number:
		n, err := strconv.ParseUint(string(v), 10, 64)
		if err != nil {
			return invalid()
		}
		return n, nil
	case float64:
		return invalid()
	case string:
		s := strings.TrimSpace(v)
		s = strings.TrimPrefix(s, "+")
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return invalid()
		}
		return n, nil
	default:
		return 0, fmt.Errorf("argument `%s` must be a number", key)
	}
}
func toolsArgPRNumber(args any) (uint64, error) {
	if _, present := serverField(args, "number"); present {
		return toolsArgU64(args, "number")
	}
	if _, present := serverField(args, "pr_number"); present {
		return toolsArgU64(args, "pr_number")
	}
	return 0, fmt.Errorf("missing required integer argument `number` (or `pr_number`)")
}
func toolsOptQuery(args any, pairs [][2]string) string {
	var out strings.Builder
	for _, pair := range pairs {
		value := serverValue(args, pair[1])
		var text string
		include := true
		encode := false
		switch v := value.(type) {
		case string:
			text = v
			include = v != ""
			encode = true
		case json.Number, float64:
			raw, err := orderedjson.Marshal(v)
			if err != nil {
				include = false
			} else {
				text = string(raw)
			}
		case bool:
			text = strconv.FormatBool(v)
		case *orderedjson.Object:
			raw, err := orderedjson.Marshal(v)
			if err != nil {
				include = false
			} else {
				text = string(raw)
				encode = true
			}
		default:
			include = false
		}
		if include {
			if encode {
				text = outward.Segment(text)
			}
			out.WriteString("&" + pair[0] + "=" + text)
		}
	}
	return out.String()
}
