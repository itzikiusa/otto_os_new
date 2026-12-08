package transcript

import (
	"sort"
	"strings"
)

func ModelName(v any) *string {
	if s, ok := v.(string); ok && s != "" {
		return &s
	}
	if _, ok := v.(map[string]any); ok {
		for _, key := range []string{"name", "id", "slug"} {
			if s, ok := at(v, key).(string); ok && s != "" {
				return &s
			}
		}
	}
	return nil
}
func contentText(v any) string {
	switch content := v.(type) {
	case string:
		return content
	case []any:
		out := ""
		for _, p := range content {
			var value *string
			if s, ok := p.(string); ok {
				value = &s
			} else if _, ok := p.(map[string]any); ok {
				value = stringValue(at(p, "text"))
			}
			if value != nil {
				if out != "" {
					out += "\n\n"
				}
				out += *value
			}
		}
		return out
	}
	return ""
}
func outputText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		return contentText(x)
	case map[string]any:
		return text(firstPresent(x, "text", "output"))
	}
	return ""
}
func commandLine(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := []string{}
		for _, p := range x {
			if s, ok := p.(string); ok {
				parts = append(parts, s)
			}
		}
		if len(parts) >= 3 && (parts[1] == "-lc" || parts[1] == "-c") {
			return strings.Join(parts[2:], " ")
		}
		return strings.Join(parts, " ")
	}
	return ""
}
func sortedKeys(obj map[string]any) []string {
	keys := make([]string, 0, len(obj))
	for key := range obj {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
func changesToPatch(changes any) (*string, *string) {
	obj, ok := changes.(map[string]any)
	if !ok {
		return nil, nil
	}
	out := ""
	var first *string
	for _, path := range sortedKeys(obj) {
		change := obj[path]
		if first == nil {
			first = copyPtr(&path)
		}
		switch text(at(change, "type")) {
		case "add":
			out += "--- /dev/null\n+++ b/" + path + "\n"
			eachLine(text(at(change, "content")), func(line string) { out += "+" + line + "\n" })
		case "delete":
			out += "--- a/" + path + "\n+++ /dev/null\n"
		default:
			out += "--- a/" + path + "\n+++ b/" + path + "\n"
			if diff, ok := at(change, "unified_diff").(string); ok {
				out += diff
				if !strings.HasSuffix(diff, "\n") {
					out += "\n"
				}
			}
		}
	}
	return nonempty(out), first
}
func mcpResult(result any) (bool, string) {
	if obj, ok := result.(map[string]any); ok {
		if err, exists := obj["Err"]; exists {
			return false, Clip(string(SourceJSON(err)), 2000)
		}
		if inner, exists := obj["Ok"]; exists {
			result = inner
		}
	}
	return !boolean(at(result, "isError")), contentText(at(result, "content"))
}
func exitCodeFailed(body string) bool {
	failed := false
	count := 0
	eachLine(body, func(line string) {
		if count < 8 {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "Process exited with code ") && strings.TrimSpace(strings.TrimPrefix(line, "Process exited with code ")) != "0" {
				failed = true
			}
		}
		count++
	})
	return failed
}
func isInjectedContext(body string) bool {
	body = strings.TrimLeft(body, " \t\r\n")
	for _, prefix := range []string{"# AGENTS.md instructions", "<environment_context>", "<permissions", "<collaboration_mode>", "<INSTRUCTIONS>", "<user_instructions>", "<turn_aborted>", "<skills_instructions>", "<memory_citation"} {
		if strings.HasPrefix(body, prefix) {
			return true
		}
	}
	return false
}
func injectedTitle(body string) string {
	body = strings.TrimLeft(body, " \t\r\n")
	if strings.HasPrefix(body, "# AGENTS.md") {
		return "AGENTS.md instructions"
	}
	if rest, ok := strings.CutPrefix(body, "<"); ok {
		if end := strings.IndexAny(rest, "> \n"); end >= 0 {
			return strings.ReplaceAll(rest[:end], "_", " ")
		}
	}
	return Clip(FirstLine(body, 60), 60)
}
func CodexFunctionTitle(name string, args any) string {
	switch name {
	case "shell", "exec_command", "shell_command", "container.exec":
		line := commandLine(firstPresent(args, "cmd", "command"))
		if line == "" {
			return name
		}
		return FirstLine(line, 120)
	case "apply_patch":
		body := ""
		if value := firstString(args, "input", "patch"); value != nil {
			body = *value
		}
		var title *string
		eachLine(body, func(line string) {
			if title != nil {
				return
			}
			for _, prefix := range []string{"*** Update File: ", "*** Add File: "} {
				if strings.HasPrefix(line, prefix) {
					s := Basename(strings.TrimSpace(strings.TrimPrefix(line, prefix)))
					title = &s
					return
				}
			}
		})
		if title != nil {
			return *title
		}
		return "apply_patch"
	case "update_plan":
		return "Update plan"
	case "write_stdin":
		return "stdin"
	}
	return name
}
func (c *CodexFolder) fileChangeArtifacts(changes any, turnID string, ts *string) {
	if obj, ok := changes.(map[string]any); ok {
		for _, path := range sortedKeys(obj) {
			if text(at(obj[path], "type")) == "delete" {
				continue
			}
			kind := ArtifactFile
			if mime := MIMEForPath(path); mime != nil && strings.HasPrefix(*mime, "image/") {
				kind = ArtifactImage
			}
			c.f.artifact(kind, &path, nil, turnID, ts)
		}
	}
}
