package ottoserver

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type ReferenceResolver struct{ references *agentrefs.Service }

func NewReferenceResolver(references *agentrefs.Service) (*ReferenceResolver, error) {
	if references == nil {
		return nil, errors.New("outward reference resolver requires actual authenticated references service")
	}
	return &ReferenceResolver{references}, nil
}
func scopePin(credential auth.Context) *string {
	if credential.MCPScope != nil && credential.MCPScope.WorkspaceID != nil && *credential.MCPScope.WorkspaceID != "" {
		value := *credential.MCPScope.WorkspaceID
		return &value
	}
	return nil
}
func cloneObject(value any) *orderedjson.Object {
	if object, ok := value.(*orderedjson.Object); ok {
		return orderedjson.Clone(object).(*orderedjson.Object)
	}
	if object, ok := value.(map[string]any); ok {
		out := orderedjson.New()
		keys := make([]string, 0, len(object))
		for k := range object {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out.Set(k, orderedjson.Clone(object[k]))
		}
		return out
	}
	return nil
}

// Fill returns nil only when source fill_refs would return None. Its caller
// keeps the original arguments in that case. Pure normalization does not mint
// a credential or inspect an inaccessible directory.
func (r *ReferenceResolver) Fill(ctx context.Context, credential auth.Context, tool string, value any, forced bool) (any, error) {
	out := cloneObject(value)
	if out == nil {
		return nil, nil
	}
	pin := scopePin(credential)
	changed := false
	for _, key := range []string{"page_id", "parent_id"} {
		if text, ok := field(out, key).(string); ok {
			if id := outward.ConfluencePageID(text); id != nil && *id != text {
				out.Set(key, *id)
				changed = true
			}
		}
	}
	for _, probe := range outward.PinProbes() {
		if probe.Tool == tool {
			if _, present := out.Remove("workspace_id"); present {
				changed = true
			}
			break
		}
	}
	workspace, ok := field(out, "workspace_id").(string)
	if pin != nil && (!ok || workspace == "") && slices.Contains(outward.PinNarrowTools(), tool) {
		out.Set("workspace_id", *pin)
		changed = true
	}
	if !refsNeedLookup(tool, out, pin != nil, forced) {
		if changed {
			return out, nil
		}
		return nil, nil
	}
	prefer := r.references.CallerSessionWorkspace(ctx, credential)
	requester, e := r.references.Open(ctx, credential)
	if e != nil {
		return nil, e
	}
	defer requester.Close()
	return r.fillWith(ctx, requester, credential, tool, out, prefer, mustLearnWorkspace(tool, pin != nil, forced))
}
func (r *ReferenceResolver) fillWith(ctx context.Context, requester *agentrefs.SelfCaller, credential auth.Context, tool string, out *orderedjson.Object, prefer *string, learn bool) (any, error) {
	if ws := argumentText(out, "workspace_id"); ws != nil && !agentrefs.LooksLikeID(*ws) {
		kind, ok := agentrefs.KindOf("workspace")
		if !ok {
			return nil, core.Error{Kind: core.Internal, Detail: "kind workspace"}
		}
		candidate, _, e := r.references.ResolveWith(ctx, requester, kind, "workspace_id", ws, nil, prefer)
		if e != nil {
			return nil, e
		}
		out.Set("workspace_id", candidate.ID)
	}
	for _, entry := range outward.RefArgs() {
		if entry.Tool != tool {
			continue
		}
		kind, ok := agentrefs.KindOf(entry.Kind)
		if !ok {
			continue
		}
		value := argumentText(out, entry.Argument)
		needs := kind.SoleDefault
		if value != nil {
			needs = !agentrefs.LooksLikeID(*value) || ((learn || argumentText(out, "workspace_id") != nil) && kind.Scope == agentrefs.Workspace)
		}
		if !needs {
			continue
		}
		var filter *string
		if kind.Scope == agentrefs.Workspace {
			filter = argumentText(out, "workspace_id")
		}
		candidate, _, e := r.references.ResolveWith(ctx, requester, kind, entry.Argument, value, filter, prefer)
		if e != nil {
			return nil, e
		}
		var id any = candidate.ID
		if kind.Key == "vault" {
			if number, e := strconv.ParseInt(candidate.ID, 10, 64); e == nil {
				id = json.Number(strconv.FormatInt(number, 10))
			}
		}
		out.Set(entry.Argument, id)
		if kind.Scope == agentrefs.Workspace && filter == nil && candidate.WorkspaceID != nil {
			out.Set("workspace_id", *candidate.WorkspaceID)
		}
	}
	if tool == "transition_issue" {
		account, key, transition := argumentText(out, "account_id"), argumentText(out, "key"), argumentText(out, "transition_id")
		if account != nil && key != nil && transition != nil {
			numeric := true
			for _, b := range []byte(*transition) {
				if b < '0' || b > '9' {
					numeric = false
					break
				}
			}
			if !numeric {
				list, e := requester.Get(ctx, "/api/v1/issue/"+outward.Segment(*account)+"/"+outward.Segment(*key)+"/transitions")
				if e != nil {
					return nil, e
				}
				id, e := outward.MatchTransition(list, *transition)
				if e != nil {
					return nil, e
				}
				out.Set("transition_id", id)
			}
		}
	}
	for _, probe := range outward.PinProbes() {
		if probe.Tool == tool {
			if scopePin(credential) != nil || (learn && argumentText(out, probe.Argument) != nil) {
				out.Remove("workspace_id")
				if id := argumentText(out, probe.Argument); id != nil {
					value, e := requester.Get(ctx, probe.RoutePrefix+outward.Segment(*id))
					if e != nil {
						return nil, e
					}
					for _, part := range strings.Split(strings.TrimPrefix(probe.JSONPointer, "/"), "/") {
						value = field(value, part)
					}
					if workspace, ok := value.(string); ok {
						out.Set("workspace_id", workspace)
					}
				}
			}
			break
		}
	}
	return out, nil
}
