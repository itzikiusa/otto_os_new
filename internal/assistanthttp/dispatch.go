package assistanthttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/assistant"
	"otto/internal/assistantdocs"
	"otto/internal/assistantrepo"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"strings"
)

func (h *Handler) dispatch(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) {
	runtime := h.o.Runtime
	threads, repo, mem := runtime.Threads(), runtime.Repo(), runtime.Memories()
	ctx, owner, id := r.Context(), a.EffectiveUser.ID, p["id"]
	var m map[string]json.RawMessage
	if schema, ok := schemas[op]; ok {
		var valid bool
		if op == "action" {
			m, valid = httpjson.OptionalDecode(w, r, schema)
		} else if op == "attachment" {
			m, valid = httpjson.DecodeLimit(w, r, schema, 30*1024*1024)
		} else {
			m, valid = httpjson.Decode(w, r, schema)
		}
		if !valid {
			return
		}
	}
	q := query{strings: map[string]string{}, limits: map[string]int64{}}
	kinds := map[string]string{}
	switch op {
	case "threads":
		kinds = map[string]string{"limit": "i64", "offset": "i64"}
	case "turns":
		kinds = map[string]string{"before": "string", "limit": "i64"}
	case "tasks":
		kinds = map[string]string{"state": "string", "thread_id": "string", "limit": "i64"}
	case "memory":
		kinds = map[string]string{"q": "string", "limit": "i64"}
	}
	if len(kinds) > 0 {
		var ok bool
		q, ok = parseQuery(w, r, kinds)
		if !ok {
			return
		}
	}
	limit := func(fallback int64) int64 {
		v, ok := q.limits["limit"]
		if ok {
			return v
		}
		return fallback
	}
	var out any
	var e error
	switch op {
	case "threads":
		var rows []assistantrepo.Thread
		rows, e = repo.ListThreadsPage(ctx, owner, limit(100), q.limits["offset"])
		if e == nil {
			for i := range rows {
				rows[i] = threads.WithStatus(ctx, rows[i])
			}
			out = rows
		}
	case "create-thread":
		provider := httpjson.StringField(m, "provider")
		pinned := provider != nil && strings.TrimSpace(*provider) != ""
		cfg, _ := threads.LoadSettings(ctx, owner)
		target := cfg.Targets.Chat
		nonempty := func(k string) *string {
			v := httpjson.StringField(m, k)
			if v != nil && strings.TrimSpace(*v) != "" {
				return v
			}
			return nil
		}
		if pinned {
			if !assistant.ValidProvider(strings.TrimSpace(*provider)) {
				e = core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("provider '%s' is not a valid provider name", *provider)}
				break
			}
			target = assistant.RouteTarget{Provider: strings.TrimSpace(*provider), Model: nonempty("model"), AccountID: nonempty("account_id")}
		}
		title := str(m, "title")
		if len(title) > 200 {
			e = core.Error{Kind: core.Invalid, Detail: "title is too long"}
			break
		}
		var row assistantrepo.Thread
		row, e = repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Title: strings.TrimSpace(title), SpaceSlot: intPtr(m, "space_slot"), Provider: target.Provider, Model: target.Model, AccountID: target.AccountID, RoutePinned: pinned, Incognito: boolValue(m, "incognito")})
		if e == nil {
			out = threads.WithStatus(ctx, row)
		}
	case "thread":
		var row assistantrepo.Thread
		row, e = repo.GetThread(ctx, owner, id)
		if e == nil {
			out = threads.WithStatus(ctx, row)
		}
	case "update-thread":
		title := httpjson.StringField(m, "title")
		if title != nil {
			if len(*title) > 200 {
				e = core.Error{Kind: core.Invalid, Detail: "title is too long"}
				break
			}
			v := strings.TrimSpace(*title)
			title = &v
		}
		var slot **int64
		if _, ok := m["space_slot"]; ok {
			v := intPtr(m, "space_slot")
			slot = &v
		}
		var row assistantrepo.Thread
		row, e = repo.UpdateThread(ctx, owner, id, title, slot)
		if e == nil {
			out = threads.WithStatus(ctx, row)
		}
	case "delete-thread":
		var row assistantrepo.Thread
		var paths []string
		row, paths, e = repo.DeleteThread(ctx, owner, id)
		if e == nil {
			runtime.Attachments().RemoveFiles(owner, paths)
			if row.SessionID != nil {
				_ = runtime.Manager().Remove(ctx, *row.SessionID)
			}
			out = map[string]any{"ok": true}
		}
	case "turns":
		if _, e = repo.GetThread(ctx, owner, id); e == nil {
			out, e = repo.ListTurns(ctx, id, q.str("before"), limit(100))
		}
	case "send":
		var req assistant.SendReq
		into(m, &req)
		out, e = threads.Send(ctx, owner, id, req, nil)
	case "attachment":
		var req assistant.AttachmentReq
		into(m, &req)
		out, e = runtime.Attachments().Upload(ctx, owner, id, req)
	case "route":
		out, e = threads.SetRoute(ctx, owner, id, httpjson.StringField(m, "provider"), httpjson.StringField(m, "model"), httpjson.StringField(m, "account_id"))
	case "delegate":
		out, e = runtime.Delegations().Delegate(ctx, a.EffectiveUser, &id, str(m, "agent_id"), str(m, "directive"))
	case "preview":
		if e = assistant.CheckTurnText(str(m, "text")); e == nil {
			out, e = threads.Preview(ctx, owner, str(m, "text"), httpjson.StringField(m, "thread_id"), boolValue(m, "voice"))
		}
	case "needs":
		out, e = repo.NeedsYou(ctx, owner)
	case "tasks":
		state := q.str("state")
		if state != nil {
			known := false
			for _, v := range assistantrepo.TaskStates() {
				if v == *state {
					known = true
				}
			}
			if !known {
				e = core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown state '%s'", *state)}
				break
			}
		}
		out, e = repo.ListTasks(ctx, owner, state, q.str("thread_id"), limit(100))
	case "create-task":
		var req assistant.CreateTaskReq
		into(m, &req)
		out, e = runtime.Tasks().Create(ctx, owner, req, false)
	case "task":
		out, e = repo.GetTask(ctx, owner, id)
	case "action":
		action := p["action"]
		switch action {
		case "approve", "deny", "takeover", "handback", "cancel":
			if a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.MCPScope != nil || a.Scope != nil {
				e = core.Error{Kind: core.Forbidden, Detail: "approvals can only be decided by a person signed in to Otto — an agent session's or MCP credential cannot approve requests"}
				break
			}
			var req assistant.DecisionReq
			into(m, &req)
			out, e = runtime.Actions().Act(ctx, a.EffectiveUser, id, action, req)
		default:
			e = core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("action '%s'", action)}
		}
	case "memory":
		accepted, pending, err := mem.List(ctx, owner, q.str("q"), limit(200))
		e = err
		if e != nil {
			break
		}
		cfg, _ := threads.LoadSettings(ctx, owner)
		profile, err := assistantdocs.ReadProfile(assistantdocs.AssistantDir(runtime.DataDir(), owner))
		e = err
		if e != nil {
			break
		}
		yes, no := []assistant.AssistantMemory{}, []assistant.AssistantMemory{}
		for _, row := range accepted {
			yes = append(yes, assistant.MemoryToWire(row))
		}
		for _, row := range pending {
			no = append(no, assistant.MemoryToWire(row))
		}
		out = map[string]any{"profile": profile, "memories": yes, "pending": no, "memory_approval": cfg.MemoryApproval}
	case "profile":
		var req struct {
			Profile struct{ Content, Version string }
		}
		into(m, &req)
		out, e = assistantdocs.SaveProfile(assistantdocs.AssistantDir(runtime.DataDir(), owner), req.Profile.Version, req.Profile.Content)
	case "add-memory":
		row, err := mem.Save(ctx, owner, assistant.MemorySave{Text: str(m, "text"), Kind: httpjson.StringField(m, "kind"), Tags: array(m, "tags"), SourceKind: "user"})
		e = err
		if e == nil {
			out = assistant.MemoryToWire(row)
		}
	case "delete-memory":
		var token string
		token, e = mem.ForgetOne(ctx, owner, id)
		if e == nil {
			mem.SettleReview(ctx, owner, id, "rejected")
			out = map[string]any{"ok": true, "undo_token": token}
		}
	case "accept":
		row, err := mem.Accept(ctx, owner, id)
		e = err
		if e == nil {
			out = assistant.MemoryToWire(row)
		}
	case "undo":
		row, err := mem.Undo(ctx, owner, strings.TrimSpace(str(m, "undo_token")))
		e = err
		if e == nil {
			out = assistant.MemoryToWire(row)
		}
	case "forget":
		tid := httpjson.StringField(m, "thread_id")
		if tid != nil {
			row, err := repo.GetThread(ctx, owner, *tid)
			e = err
			if e != nil {
				break
			}
			if row.Incognito {
				e = core.Error{Kind: core.Invalid, Detail: "this is an incognito thread: no memory reads or writes"}
				break
			}
		}
		gone, tokens, err := mem.ForgetMatching(ctx, owner, str(m, "query"))
		e = err
		if e != nil {
			break
		}
		if tid != nil {
			mem.ForgotChip(ctx, owner, *tid, gone, tokens)
		}
		rows := []assistant.AssistantMemory{}
		for _, row := range gone {
			rows = append(rows, assistant.MemoryToWire(row))
		}
		out = map[string]any{"forgotten": rows, "undo_tokens": tokens}
	case "hermes-preview":
		out = mem.HermesPreview(ctx, owner, assistant.HermesDirectory(runtime.Home()))
	case "hermes-import":
		out = mem.ImportHermes(ctx, owner, assistant.HermesDirectory(runtime.Home()))
	case "routing":
		out, _ = threads.LoadSettings(ctx, owner)
	case "put-routing":
		raw, ok := httpjson.DecodeField(w, r, httpjson.Field{Kind: httpjson.Value})
		if !ok {
			return
		}
		current, _ := threads.LoadSettings(ctx, owner)
		var cfg assistant.RoutingSettings
		cfg, e = assistant.MergeSettings(current, raw)
		if e != nil {
			e = core.Error{Kind: core.Invalid, Detail: e.Error()}
			break
		}
		e = threads.SaveSettings(ctx, owner, cfg)
		if e == nil {
			out, _ = threads.LoadSettings(ctx, owner)
		}
	case "limits":
		_, out = threads.LoadSettings(ctx, owner)
	case "tool":
		raw, ok := httpjson.DecodeField(w, r, httpjson.Field{Kind: httpjson.Value})
		if !ok {
			return
		}
		out, e = runtime.Tools().Run(ctx, a, p["tool"], raw)
	}
	if e != nil {
		problem(w, e)
		return
	}
	respond(w, 200, out)
}
