package producthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/workspaces"
	"strings"
)

func storySettingsSchema(child bool) httpjson.Schema {
	option := func(n string, k httpjson.Kind) httpjson.Field {
		return httpjson.Field{Name: n, Kind: k, Nullable: true, Default: true}
	}
	if child {
		return httpjson.Schema{Name: "CreateChildReq", Fields: []httpjson.Field{option("title", httpjson.String), option("tree_kind", httpjson.String), option("folder", httpjson.String)}}
	}
	return httpjson.Schema{Name: "UpdateStoryReq", Fields: []httpjson.Field{option("cwd", httpjson.String), option("stage", httpjson.String), option("watch_enabled", httpjson.Bool), option("watch_cadence_min", httpjson.Int64), option("tags", httpjson.String), option("parent_id", httpjson.String), option("tree_kind", httpjson.String), option("folder", httpjson.String)}}
}
func (h *Handler) storySettings(w http.ResponseWriter, r *http.Request, a auth.Context, child bool, sid string) {
	fields, ok := httpjson.Decode(w, r, storySettingsSchema(child))
	if !ok {
		return
	}
	ctx := r.Context()
	story, err := h.o.Repository.GetStory(ctx, sid)
	if err == nil {
		err = h.roles.Check(ctx, a.EffectiveUser, story.WorkspaceID, auth.Editor)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	str := func(key string) *string { return httpjson.StringField(fields, key) }
	if child {
		title := str("title")
		if title != nil {
			trimmed := strings.TrimSpace(*title)
			title = &trimmed
			if trimmed == "" {
				title = nil
			}
		}
		kind, folder := "doc", ""
		if v := str("tree_kind"); v != nil {
			kind = *v
		}
		if v := str("folder"); v != nil {
			folder = *v
		}
		value, e := h.o.Service.CreateChild(ctx, sid, a.EffectiveUser.ID, title, kind, folder)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, value)
		return
	}
	patch := productrepo.StoryPatch{Stage: str("stage"), WatchEnabled: httpjson.BoolField(fields, "watch_enabled"), Tags: str("tags"), Folder: str("folder")}
	if value := str("tree_kind"); value != nil {
		kind, e := product.ValidateTreeKind(*value)
		if e != nil {
			problem(w, r, e)
			return
		}
		patch.TreeKind = &kind
	}
	if _, present := fields["parent_id"]; present {
		parent := str("parent_id")
		if parent != nil {
			if e := h.o.Service.ValidateParent(ctx, *parent, &sid); e != nil {
				problem(w, r, e)
				return
			}
		}
		patch.ParentID = &parent
	}
	if value := str("cwd"); value != nil {
		if strings.TrimSpace(*value) != "" {
			if h.o.Home == "" || h.o.TempDir == "" {
				problem(w, r, core.Error{Kind: core.Internal, Detail: "Product HTTP requires captured CWD host roots"})
				return
			}
			var root *string
			if ws, e := workspaces.New(h.o.Store).Get(ctx, story.WorkspaceID); e == nil {
				root = &ws.RootPath
			}
			cwd, e := product.ValidateAgentCWD(*value, root, h.o.Home, h.o.TempDir)
			if e != nil {
				problem(w, r, e)
				return
			}
			value = &cwd
		}
		patch.CWD = &value
	}
	if raw, exists := fields["watch_cadence_min"]; exists && string(raw) != "null" {
		var n int64
		if err = json.Unmarshal(raw, &n); err != nil {
			problem(w, r, err)
			return
		}
		patch.WatchCadenceMin = &n
	}
	if patch.Folder != nil {
		folder := strings.TrimSpace(*patch.Folder)
		patch.Folder = &folder
	}
	updated, err := h.o.Repository.UpdateStory(ctx, sid, patch)
	if err == nil {
		_, err = h.o.Repository.AddEvent(ctx, productrepo.NewEvent{StoryID: sid, Section: "story", Kind: "patch", Summary: "Story settings updated", ActorID: &a.EffectiveUser.ID})
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	write(w, r, 200, updated)
}
