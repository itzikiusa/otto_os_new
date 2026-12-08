package transcript

import (
	"fmt"
	"strings"
)

func (c *CodexFolder) event(index uint64, v, p any) {
	f := c.f
	ts := stringValue(at(v, "timestamp"))
	kind, typed := at(p, "type").(string)
	switch kind {
	case "item_completed":
		c.item(index, v, p)
	case "token_count":
		info := at(p, "info")
		c.tokens(at(info, "total_token_usage"))
		c.turnTokens(index, at(info, "total_token_usage"), at(info, "last_token_usage"))
	case "task_started":
		if !c.newEra {
			c.curAssistant = nil
		}
	case "task_complete", "turn_aborted":
		var turn *int
		if c.newEra {
			if id, ok := at(p, "turn_id").(string); ok {
				if t, ok := c.turnsByID[id+":a"]; ok {
					turn = &t
				}
			}
		} else {
			turn = c.curAssistant
			if turn == nil {
				turn = f.lastTurnWithRole(RoleAssistant)
			}
		}
		if turn != nil {
			if last, ok := at(p, "last_agent_message").(string); ok {
				hasText := false
				for _, b := range f.turns[*turn].Turn.Blocks {
					if b.Kind == "text" {
						hasText = true
					}
				}
				if !hasText && strings.TrimSpace(last) != "" {
					c.textBlock(*turn, last, ts, index)
				}
			}
			if ms := U64Of(p, "duration_ms"); ms != nil {
				f.turns[*turn].Turn.DurationMS = ms
				f.addDuration(*ms)
			}
			f.touch(*turn, index)
			if kind == "turn_aborted" {
				f.note(turn, SystemNote{Kind: NoteOther, Title: "Turn aborted (" + stringOr(at(p, "reason"), "interrupted") + ")"}, index)
			}
		}
		if !c.newEra {
			c.curAssistant = nil
		}
	case "user_message":
		if !c.newEra {
			c.userTurnOld(text(at(p, "message")), ts, index)
		}
	case "agent_message":
		if !c.newEra {
			turn := c.assistantTurn(ts, index)
			c.textBlock(turn, text(at(p, "message")), ts, index)
		}
	case "patch_apply_end":
		if c.newEra {
			return
		}
		ok := true
		if value, isBool := at(p, "success").(bool); isBool {
			ok = value
		}
		changes := at(p, "changes")
		patch, path := changesToPatch(changes)
		result := resultFromText(ok, text(at(p, "stdout")), nil)
		result.Patch = patch
		result.FilePath = path
		turn := c.assistantTurn(ts, index)
		turnID := f.turns[turn].Turn.ID
		callID := text(at(p, "call_id"))
		var target *blockRef
		if ref, ok := f.toolCalls[callID]; ok {
			target = &ref
		} else if n := len(c.pendingPatchCalls); n > 0 {
			ref := c.pendingPatchCalls[n-1]
			c.pendingPatchCalls = c.pendingPatchCalls[:n-1]
			target = &ref
		}
		if target != nil {
			if slot := f.resultMut(*target); slot != nil {
				slot.Patch = copyPtr(result.Patch)
				slot.FilePath = copyPtr(result.FilePath)
				slot.OK = slot.OK && ok
				slot.Cap()
			} else {
				block := &f.turns[target.turn].Turn.Blocks[target.block]
				if block.Kind == "tool_call" {
					block.Result = &result
				}
			}
			f.touch(target.turn, index)
		} else {
			title := "apply_patch"
			if path != nil {
				title = Basename(*path)
			}
			f.pushToolCall(turn, callID, "apply_patch", ToolEdit, title, map[string]any{"changes": changes}, &result, index)
		}
		c.fileChangeArtifacts(changes, turnID, ts)
	case "mcp_tool_call_end":
		if c.newEra {
			return
		}
		inv := at(p, "invocation")
		server, tool := stringOr(at(inv, "server"), "mcp"), stringOr(at(inv, "tool"), "tool")
		ok, body := mcpResult(at(p, "result"))
		turn := c.assistantTurn(ts, index)
		result := resultFromText(ok, body, nil)
		f.pushToolCall(turn, text(at(p, "call_id")), "mcp__"+server+"__"+tool, ToolMCP, server+" · "+tool, at(inv, "arguments"), &result, index)
	case "web_search_end":
		if c.newEra {
			return
		}
		q := text(at(p, "query"))
		turn := c.assistantTurn(ts, index)
		result := resultFromText(true, "", nil)
		f.pushToolCall(turn, text(at(p, "call_id")), "web_search", ToolWeb, Clip(q, 120), at(p, "action"), &result, index)
	case "image_generation_end":
		turn := c.assistantTurnAny(ts, index)
		var revised *string
		if value := stringValue(at(p, "revised_prompt")); value != nil {
			v := Clip(*value, 500)
			revised = &v
		}
		result := resultFromText(text(at(p, "status")) != "failed", "", nil)
		f.pushToolCall(turn, text(at(p, "call_id")), "image_generation", ToolOther, "Generate image", map[string]any{"revised_prompt": revised}, &result, index)
	case "context_compacted":
		if !c.newEra {
			f.note(f.lastTurn(), SystemNote{Kind: NoteCompaction, Title: "Context compacted"}, index)
		}
	case "thread_settings_applied":
		if model := ModelName(at(at(p, "thread_settings"), "model")); model != nil {
			f.model = model
		}
	default:
		quiet := false
		for _, known := range []string{"agent_message_delta", "agent_reasoning", "agent_reasoning_delta", "reasoning_content_delta", "exec_command_begin", "exec_command_output_delta", "exec_command_end", "patch_apply_begin", "mcp_tool_call_begin", "web_search_begin", "item_started", "item_updated", "turn_diff", "background_event", "exec_approval_request", "apply_patch_approval_request", "plan_update", "session_configured", "warning", "error", "stream_error", "mcp_startup_update", "mcp_list_tools_response", "shutdown_complete", "image_generation_begin"} {
			if kind == known {
				quiet = true
				break
			}
		}
		if quiet {
			if kind == "error" || kind == "stream_error" || kind == "warning" {
				var body *string
				if value := stringValue(at(p, "message")); value != nil {
					v := Clip(*value, 300)
					body = &v
				}
				f.note(f.lastTurn(), SystemNote{Kind: NoteOther, Title: kind, Body: body}, index)
			}
			return
		}
		if !typed {
			kind = "(untyped)"
		}
		f.unknown("event_msg/"+kind, index)
	}
}
func (c *CodexFolder) item(index uint64, v, p any) {
	f := c.f
	ts := stringValue(at(v, "timestamp"))
	turnID := text(at(p, "turn_id"))
	item := at(p, "item")
	id := text(at(item, "id"))
	kind, typed := at(item, "type").(string)
	switch kind {
	case "UserMessage":
		body := contentText(at(item, "content"))
		turn := c.turnFor(turnID, RoleUser, ts, index)
		if f.firstPrompt == nil && strings.TrimSpace(body) != "" {
			v := Clip(body, 300)
			f.firstPrompt = &v
		}
		f.pushBlock(turn, Block{Kind: "text", MD: body}, index)
		for _, key := range []string{"images", "local_images"} {
			images, _ := at(item, key).([]any)
			for _, img := range images {
				path := stringValue(img)
				if path == nil {
					path = stringValue(at(img, "path"))
				}
				if path != nil {
					f.artifact(ArtifactImage, path, nil, f.turns[turn].Turn.ID, ts)
				}
			}
		}
	case "AgentMessage":
		turn := c.turnFor(turnID, RoleAssistant, ts, index)
		c.textBlock(turn, contentText(at(item, "content")), ts, index)
	case "Reasoning":
		f.stats.ReasoningSteps++
		turn := c.turnFor(turnID, RoleAssistant, ts, index)
		f.turns[turn].Turn.ReasoningSteps++
	case "CommandExecution":
		command := commandLine(at(item, "command"))
		ok := text(at(item, "status")) != "failed"
		if exit := U64Of(item, "exit_code"); exit != nil {
			ok = *exit == 0
		}
		out := text(at(item, "aggregated_output"))
		if out == "" {
			out = text(at(item, "stdout"))
			if stderr, ok := at(item, "stderr").(string); ok && strings.TrimSpace(stderr) != "" {
				if out != "" {
					out += "\n"
				}
				out += stderr
			}
		}
		turn := c.turnFor(turnID, RoleAssistant, ts, index)
		result := resultFromText(ok, out, nil)
		f.pushToolCall(turn, id, "shell", ToolShell, FirstLine(command, 120), map[string]any{"command": command, "cwd": stringValue(at(item, "cwd")), "exit_code": at(item, "exit_code")}, &result, index)
	case "FileChange":
		changes := at(item, "changes")
		ok := text(at(item, "status")) != "failed"
		turn := c.turnFor(turnID, RoleAssistant, ts, index)
		turnKey := f.turns[turn].Turn.ID
		stdout := text(at(item, "stdout"))
		anyChange := false
		if obj, okObj := changes.(map[string]any); okObj {
			for n, path := range sortedKeys(obj) {
				anyChange = true
				change := obj[path]
				ctype := stringOr(at(change, "type"), "update")
				tool := ToolEdit
				if ctype == "add" {
					tool = ToolWrite
				}
				var patch *string
				if diff, ok := at(change, "unified_diff").(string); ok {
					v := "--- a/" + path + "\n+++ b/" + path + "\n" + diff
					patch = &v
				} else if content, ok := at(change, "content").(string); ok {
					lines := []string{}
					eachLine(content, func(line string) { lines = append(lines, "+"+line) })
					v := strings.Join(lines, "\n")
					patch = &v
				}
				body := ""
				callID := id
				if n == 0 {
					body = stdout
				} else {
					callID = fmt.Sprintf("%s:%d", id, n)
				}
				result := resultFromText(ok, body, nil)
				result.Patch = patch
				result.FilePath = copyPtr(&path)
				f.pushToolCall(turn, callID, "apply_patch", tool, ctype+" "+Basename(path), map[string]any{"path": path, "type": ctype}, &result, index)
			}
		}
		if !anyChange {
			result := resultFromText(ok, stdout, nil)
			f.pushToolCall(turn, id, "apply_patch", ToolEdit, "apply_patch", nil, &result, index)
		}
		c.fileChangeArtifacts(changes, turnKey, ts)
	case "McpToolCall":
		server, tool := stringOr(at(item, "server"), "mcp"), stringOr(at(item, "tool"), "tool")
		ok, body := mcpResult(at(item, "result"))
		ok = ok && text(at(item, "status")) != "failed"
		turn := c.turnFor(turnID, RoleAssistant, ts, index)
		result := resultFromText(ok, body, nil)
		f.pushToolCall(turn, id, "mcp__"+server+"__"+tool, ToolMCP, server+" · "+tool, at(item, "arguments"), &result, index)
	case "ContextCompaction":
		turn := c.turnFor(turnID, RoleAssistant, ts, index)
		f.note(&turn, SystemNote{Kind: NoteCompaction, Title: "Context compacted"}, index)
	case "Extension":
		kind := stringOr(at(item, "kind"), "extension")
		q := text(at(item, "query"))
		results, _ := at(item, "results").([]any)
		turn := c.turnFor(turnID, RoleAssistant, ts, index)
		tool := ToolOther
		if strings.HasPrefix(kind, "web") {
			tool = ToolWeb
		}
		title := kind
		if q != "" {
			title = Clip(q, 120)
		}
		result := resultFromText(true, fmt.Sprintf("%d result(s)", len(results)), nil)
		f.pushToolCall(turn, id, kind, tool, title, at(item, "action"), &result, index)
	case "ImageView":
		path := text(at(item, "path"))
		for strings.HasPrefix(path, "file://") {
			path = strings.TrimPrefix(path, "file://")
		}
		turn := c.turnFor(turnID, RoleAssistant, ts, index)
		result := resultFromText(true, "", nil)
		f.pushToolCall(turn, id, "view_image", ToolRead, Basename(path), map[string]any{"path": path}, &result, index)
	default:
		if !typed {
			kind = "(untyped)"
		}
		f.unknown("item/"+kind, index)
	}
}
