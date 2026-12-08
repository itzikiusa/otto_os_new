package mcpstdio

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"otto/internal/core"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

type toolsTwinReply struct{ kind, key string }
type toolsTwinCall struct {
	method, path string
	arguments    any
	body         any
	reply        toolsTwinReply
}

func toolsTwinRoute(name string, args any, workspace, session *string) (*toolsTwinCall, error) {
	rows, err := routingRows("routed_twins")
	if err != nil {
		return nil, err
	}
	var scope string
	reply := toolsTwinReply{}
	for _, row := range rows {
		tuple, ok := row.([]any)
		if !ok || len(tuple) != 3 {
			return nil, errors.New("invalid source twin routing tuple")
		}
		if tuple[0] != name {
			continue
		}
		scope, ok = tuple[1].(string)
		if !ok {
			return nil, errors.New("invalid source twin scope")
		}
		if kind, ok := tuple[2].(string); ok {
			reply.kind = kind
		} else {
			reply.kind = serverString(tuple[2], "kind")
			reply.key = serverString(tuple[2], "key")
		}
		break
	}
	if scope == "" {
		return nil, nil
	}
	short := strings.TrimPrefix(name, "otto_")
	for _, spec := range nativeGovernedSpecs() {
		if spec["name"] != "otto."+short {
			continue
		}
		if properties, ok := serverValue(spec["inputSchema"], "properties").(*orderedjson.Object); ok {
			properties.Range(func(key string, property any) bool {
				value, present := serverField(args, key)
				_, isString := value.(string)
				if serverString(property, "type") == "string" && present && value != nil && !isString {
					err = fmt.Errorf("argument `%s` must be a string", key)
					return false
				}
				return true
			})
		}
		break
	}
	if err != nil {
		return nil, err
	}
	out, ok := orderedjson.Clone(args).(*orderedjson.Object)
	if !ok {
		out = orderedjson.New()
	}
	switch scope {
	case "Plain":
	case "Workspace":
		if workspace == nil || *workspace == "" {
			return nil, errors.New("no workspace context (OTTO_WORKSPACE_ID unset)")
		}
		out.Set("workspace_id", *workspace)
	case "CallingSession":
		out = objectSwapRemove(out, "session_id")
		if session != nil {
			out.Set("session_id", *session)
		}
	case "PrNumber":
		number, err := toolsArgPRNumber(args)
		if err != nil {
			return nil, err
		}
		out.Set("number", json.Number(fmt.Sprint(number)))
	default:
		return nil, errors.New("unknown source native twin scope")
	}
	call, err := outward.RouteFor(short, out)
	if err != nil {
		var invalid core.Error
		if errors.As(err, &invalid) && invalid.Kind == core.Invalid {
			message := invalid.Detail
			if strings.HasPrefix(message, "missing required") {
				message = strings.ReplaceAll(message, "'", "`")
			}
			return nil, errors.New(message)
		}
		return nil, err
	}
	path, ok := strings.CutPrefix(call.Path, "/api/v1")
	if !ok {
		return nil, fmt.Errorf("%s: the outward twin is not an /api/v1 route", name)
	}
	var body any
	if call.HasBody {
		switch value := call.Body.(type) {
		case *orderedjson.Object:
			kept := orderedjson.New()
			value.Range(func(key string, item any) bool {
				if item != nil {
					kept.Set(key, orderedjson.Clone(item))
				}
				return true
			})
			body = kept
		case map[string]any:
			// Existing unreviewed route helpers still return maps. Keep their values
			// intact, including f64 bits; do not serialize/reparse to change kinds.
			kept := map[string]any{}
			for key, item := range value {
				if item != nil {
					kept[key] = orderedjson.Clone(item)
				}
			}
			body = kept
		default:
			body = orderedjson.Clone(value)
		}
	}
	return &toolsTwinCall{method: call.Method, path: path, body: body, arguments: out, reply: reply}, nil
}
