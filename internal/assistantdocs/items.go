package assistantdocs

import (
	"otto/internal/core"
	"strings"
)

type MemoryItem struct {
	Line    int    `json:"line"`
	Text    string `json:"text"`
	Source  string `json:"source"`
	Section string `json:"section"`
	Raw     string `json:"raw"`
}

func sourceLines(s string) []string {
	if s == "" {
		return nil
	}
	a := strings.Split(s, "\n")
	if strings.HasSuffix(s, "\n") {
		a = a[:len(a)-1]
	}
	for i := range a {
		if i < len(a)-1 || strings.HasSuffix(s, "\n") {
			a[i] = strings.TrimSuffix(a[i], "\r")
		}
	}
	return a
}
func bullet(s string) (string, bool) {
	if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") {
		s = strings.TrimSpace(s[2:])
		return s, s != ""
	}
	return "", false
}
func splitSource(s string) (string, string) {
	if strings.HasPrefix(s, "[") {
		if i := strings.Index(s, "]"); i >= 0 {
			tag := strings.TrimSpace(s[1:i])
			b := []byte(tag)
			for i, c := range b {
				if c >= 'A' && c <= 'Z' {
					b[i] = c + 32
				}
			}
			tag = string(b)
			switch tag {
			case "chat", "slack", "telegram", "vault", "run", "user":
				return tag, strings.TrimSpace(s[i+1:])
			}
		}
	}
	return "notes", s
}
func ParseItems(md string) []MemoryItem {
	out := []MemoryItem{}
	section := ""
	for i, line := range sourceLines(md) {
		if strings.HasPrefix(line, "#") {
			section = strings.TrimSpace(strings.TrimLeft(line, "#"))
			continue
		}
		if b, ok := bullet(line); ok {
			s, text := splitSource(b)
			out = append(out, MemoryItem{i, text, s, section, line})
		}
	}
	return out
}
func EditItem(md string, line int, expected string, text *string) (string, error) {
	lines := sourceLines(md)
	if line < 0 || line >= len(lines) {
		return "", fail(core.Conflict, "that memory item no longer exists — reload")
	}
	body, ok := bullet(lines[line])
	if lines[line] != expected || !ok {
		return "", fail(core.Conflict, "the agent changed this memory since you opened it — reload and try again")
	}
	out := []string{}
	replacement := ""
	if text != nil {
		s := strings.TrimSpace(*text)
		if s == "" {
			return "", fail(core.Invalid, "memory text is empty — use Forget")
		}
		if strings.Contains(s, "\n") {
			return "", fail(core.Invalid, "a memory item is one line")
		}
		old, _ := splitSource(body)
		newSource, _ := splitSource(s)
		if newSource == "notes" && old != "notes" {
			s = "[" + old + "] " + s
		}
		replacement = "- " + s
	}
	for i, s := range lines {
		if i != line {
			out = append(out, s)
		} else if text != nil {
			out = append(out, replacement)
		}
	}
	s := strings.Join(out, "\n")
	if strings.HasSuffix(md, "\n") {
		s += "\n"
	}
	return s, nil
}

const TaggingInstruction = "Write each memory as ONE top-level bullet that starts with where you learned it: `- [run] …` (an automated run), `- [chat] …` (a chat with the user), `- [slack] …` / `- [telegram] …` (a channel conversation), `- [vault] …` (a document). The user reviews, edits and deletes these items in the Memory inspector."
