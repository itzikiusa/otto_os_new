package mcpstdio

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

//go:embed routing_metadata.json
var routingMetadataBytes []byte
var routingMetadataOnce = sync.OnceValues(func() (*orderedjson.Object, error) {
	value, err := orderedjson.Decode(routingMetadataBytes)
	if err != nil {
		return nil, err
	}
	object, ok := value.(*orderedjson.Object)
	if !ok {
		return nil, errors.New("invalid source routing metadata")
	}
	return object, nil
})

func routingRows(key string) ([]any, error) {
	root, err := routingMetadataOnce()
	if err != nil {
		return nil, err
	}
	rows, ok := serverValue(root, key).([]any)
	if !ok {
		return nil, fmt.Errorf("missing source routing metadata %s", key)
	}
	return rows, nil
}

type nativeReference struct {
	argument, kind string
	reference      *string
}

func toolsNativeRefPlan(name string, args any) ([]nativeReference, error) {
	text := func(key string) *string {
		value := serverValue(args, key)
		switch v := value.(type) {
		case string:
			trimmed := strings.TrimSpace(v)
			if trimmed != "" {
				return &trimmed
			}
		case json.Number, float64:
			raw, err := orderedjson.Marshal(v)
			if err == nil {
				text := string(raw)
				return &text
			}
		}
		return nil
	}
	plan := []nativeReference{}
	if ws := text("workspace_id"); ws != nil && !agentrefs.LooksLikeID(*ws) {
		plan = append(plan, nativeReference{argument: "workspace_id", kind: "workspace", reference: ws})
	}
	rows, err := routingRows("refs")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		tuple, ok := row.([]any)
		if !ok || len(tuple) != 3 {
			return nil, errors.New("invalid native source reference tuple")
		}
		if tuple[0] != name {
			continue
		}
		arg, ok := tuple[1].(string)
		if !ok {
			return nil, errors.New("invalid native source argument")
		}
		kind, ok := tuple[2].(string)
		if !ok {
			return nil, errors.New("invalid native source kind")
		}
		reference := text(arg)
		if reference != nil && !agentrefs.LooksLikeID(*reference) || reference == nil && kind == "issue_account" {
			plan = append(plan, nativeReference{argument: arg, kind: kind, reference: reference})
		}
	}
	return plan, nil
}
func toolsDirectoryPath(kind string, args any, sessionWS *string) string {
	path := "/refs/directory?kind=" + outward.Segment(kind) + toolsOptQuery(args, [][2]string{{"workspace_id", "workspace_id"}})
	if sessionWS != nil && *sessionWS != "" {
		path += "&prefer_workspace_id=" + outward.Segment(*sessionWS)
	}
	return path
}
func toolsResolveRepoPath(args any) string {
	query := strings.TrimLeft(toolsOptQuery(args, [][2]string{{"ref", "repo_id"}, {"workspace_id", "workspace_id"}}), "&")
	if query == "" {
		return "/git/repos/resolve"
	}
	return "/git/repos/resolve?" + query
}
func toolsResolveNativeRefs(ctx context.Context, http *toolsHTTP, name string, args any) (*orderedjson.Object, error) {
	plan, err := toolsNativeRefPlan(name, args)
	if err != nil {
		return nil, err
	}
	if len(plan) == 0 {
		return nil, nil
	}
	out, ok := orderedjson.Clone(args).(*orderedjson.Object)
	if !ok {
		out = orderedjson.New()
	}
	for _, ref := range plan {
		path := "/refs/resolve?kind=" + outward.Segment(ref.kind) + "&arg=" + outward.Segment(ref.argument)
		if ref.reference != nil {
			path += "&ref=" + outward.Segment(*ref.reference)
		}
		if http.creds.workspaceID != nil && *http.creds.workspaceID != "" {
			path += "&prefer_workspace_id=" + outward.Segment(*http.creds.workspaceID)
		}
		value, err := http.json(ctx, "GET", path, nil, toolsCallTimeout)
		if err != nil {
			if strings.HasPrefix(err.Error(), "request failed") || strings.HasPrefix(err.Error(), "upstream timeout") {
				return nil, nil
			}
			return nil, err
		}
		id, ok := serverValue(value, "id").(string)
		if !ok {
			return nil, fmt.Errorf("%s: resolution returned no id", ref.argument)
		}
		var resolved any = id
		if ref.kind == "vault" {
			if number, err := strconv.ParseInt(id, 10, 64); err == nil {
				resolved = json.Number(strconv.FormatInt(number, 10))
			}
		}
		out.Set(ref.argument, resolved)
	}
	return out, nil
}

// sourceTaskDrop represents the source Tokio task's isolated indexing panic.
// The actor must omit this request's reply/audit, release its slot and remain
// healthy. It is not a tool-level refusal and never panics the Go process.
type sourceTaskDrop struct{}

func (sourceTaskDrop) Error() string  { return "native request task ended without a reply" }
func isSourceTaskDrop(err error) bool { var drop sourceTaskDrop; return errors.As(err, &drop) }
func toolsResolveRepoArg(ctx context.Context, http *toolsHTTP, args any) (any, error) {
	value, err := http.json(ctx, "GET", toolsResolveRepoPath(args), nil, toolsCallTimeout)
	if err != nil {
		return nil, err
	}
	id, ok := serverValue(serverValue(value, "repo"), "id").(string)
	if !ok {
		return nil, errors.New("repo resolution returned no repo")
	}
	var out *orderedjson.Object
	if args == nil {
		out = orderedjson.New()
	} else {
		out, ok = orderedjson.Clone(args).(*orderedjson.Object)
		if !ok {
			return nil, sourceTaskDrop{}
		}
	}
	out.Set("repo_id", id)
	return out, nil
}
