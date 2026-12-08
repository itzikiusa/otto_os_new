package transcript

import (
	"otto/internal/serdejson"
)

func (c *CodexFolder) responseItem(index uint64, v, p any) {
	if c.newEra {
		return
	}
	f := c.f
	ts := stringValue(at(v, "timestamp"))
	kind, typed := at(p, "type").(string)
	switch kind {
	case "reasoning":
		f.stats.ReasoningSteps++
		turn := c.assistantTurn(ts, index)
		f.turns[turn].Turn.ReasoningSteps++
	case "message":
		body := contentText(at(p, "content"))
		role, hasRole := at(p, "role").(string)
		switch role {
		case "user":
			if c.hasUserEvents && !isInjectedContext(body) {
				return
			}
			if isInjectedContext(body) {
				f.note(f.lastTurn(), SystemNote{Kind: NoteSystemReminder, Title: injectedTitle(body)}, index)
			} else {
				c.userTurnOld(body, ts, index)
			}
		case "assistant":
			if c.hasAgentEvents {
				return
			}
			turn := c.assistantTurn(ts, index)
			c.textBlock(turn, body, ts, index)
		case "developer", "system":
			f.note(f.lastTurn(), SystemNote{Kind: NoteSystemReminder, Title: injectedTitle(body)}, index)
		default:
			if !hasRole {
				role = "?"
			}
			f.unknown("message/"+role, index)
		}
	case "function_call":
		name := stringOr(at(p, "name"), "tool")
		args := at(p, "arguments")
		if value, ok := args.(string); ok {
			if _, err := serdejson.ParseValue([]byte(value)); err == nil {
				args = ParseLine(value)
			}
		}
		turn := c.assistantTurn(ts, index)
		ref := f.pushToolCall(turn, text(at(p, "call_id")), name, ToolKindForCodexFunction(name), CodexFunctionTitle(name, args), args, nil, index)
		if name == "apply_patch" {
			c.pendingPatchCalls = append(c.pendingPatchCalls, ref)
		}
	case "function_call_output", "custom_tool_call_output":
		callID := text(at(p, "call_id"))
		body := outputText(at(p, "output"))
		result := resultFromText(!exitCodeFailed(body), body, nil)
		if f.attachResult(callID, result, index) == nil {
			preview := Clip(body, 300)
			f.note(f.lastTurn(), SystemNote{Kind: NoteOther, Title: "Orphan tool output", Body: &preview}, index)
		}
	case "custom_tool_call":
		name := stringOr(at(p, "name"), "exec")
		input := text(at(p, "input"))
		turn := c.assistantTurn(ts, index)
		title := FirstLine(input, 120)
		if name == "apply_patch" {
			title = CodexFunctionTitle(name, map[string]any{"input": input})
		}
		tool := ToolKindForCodexFunction(name)
		if name == "exec" {
			tool = ToolShell
		}
		ref := f.pushToolCall(turn, text(at(p, "call_id")), name, tool, title, map[string]any{"script": Clip(input, 4000)}, nil, index)
		if name == "apply_patch" {
			c.pendingPatchCalls = append(c.pendingPatchCalls, ref)
		}
	case "local_shell_call":
		action := at(p, "action")
		command := commandLine(at(action, "command"))
		turn := c.assistantTurn(ts, index)
		f.pushToolCall(turn, text(at(p, "call_id")), "shell", ToolShell, FirstLine(command, 120), map[string]any{"command": command}, nil, index)
	case "web_search_call", "image_generation_call", "compaction":
	default:
		if !typed {
			kind = "(untyped)"
		}
		f.unknown("response_item/"+kind, index)
	}
}
