// Package slashcommands implements the source provider composer catalog over captured filesystem roots.
package slashcommands

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type Command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
}

var claude_builtins = [][2]string{{"add-dir", "Add a working directory to this session"}, {"agents", "Manage subagent definitions"}, {"bug", "Report a bug to Anthropic"}, {"clear", "Clear the conversation history"}, {"compact", "Compact the conversation, optionally with focus instructions"}, {"config", "Open settings"}, {"context", "Show what is using the context window"}, {"cost", "Show token usage and cost for this session"}, {"doctor", "Check the Claude Code installation"}, {"exit", "Exit the CLI"}, {"export", "Export the conversation to a file"}, {"help", "Show help and available commands"}, {"init", "Create a CLAUDE.md for this project"}, {"mcp", "Manage MCP servers"}, {"memory", "Edit CLAUDE.md memory files"}, {"model", "Switch the model"}, {"permissions", "View or update permissions"}, {"plan", "Switch to plan mode"}, {"resume", "Resume a previous conversation"}, {"review", "Review a pull request"}, {"rewind", "Rewind the conversation and files to a checkpoint"}, {"stats", "Show session statistics"}, {"status", "Show account and system status"}, {"terminal-setup", "Install Shift+Enter key binding"}, {"usage", "Show plan usage limits"}, {"vim", "Toggle vim editing mode"}}
var codex_builtins = [][2]string{{"clear", "Clear the conversation"}, {"compact", "Summarize the conversation to free context"}, {"diff", "Show the git diff of the working tree"}, {"init", "Create an AGENTS.md for this project"}, {"mention", "Mention a file"}, {"model", "Choose the model and reasoning effort"}, {"new", "Start a new chat"}, {"quit", "Exit Codex"}, {"review", "Review the current changes"}, {"status", "Show session configuration and token usage"}}

func description(body string) string {
	lines := strings.Split(body, "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for _, line := range lines[1:] {
			line = strings.TrimSpace(line)
			if line == "---" {
				break
			}
			if v, ok := strings.CutPrefix(line, "description:"); ok {
				v = strings.Trim(strings.TrimSpace(v), "\"'")
				if v != "" {
					return clip(v)
				}
				break
			}
		}
	}
	inFM := false
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if i == 0 && line == "---" {
			inFM = true
			continue
		}
		if inFM {
			if line == "---" {
				inFM = false
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") && strings.TrimSpace(strings.TrimLeft(line, "#")) == "" {
			continue
		}
		return clip(strings.TrimSpace(strings.TrimLeft(line, "#")))
	}
	return ""
}
func clip(s string) string {
	r := []rune(s)
	if len(r) <= 160 {
		return s
	}
	return string(r[:159]) + "…"
}
func read(path string) (string, bool) {
	b, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}
func join(base, child string) string {
	if base == "" {
		return child
	}
	if strings.HasSuffix(base, string(os.PathSeparator)) {
		return base + child
	}
	return base + string(os.PathSeparator) + child
}
func commands(dir, prefix, source string, depth int, out map[string]Command) {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !utf8.ValidString(name) {
			continue
		}
		p := join(dir, name)
		m, e := os.Stat(p)
		if e != nil {
			continue
		}
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		if strings.HasPrefix(name, ".") && !strings.Contains(name[1:], ".") {
			stem = name
		}
		if m.IsDir() {
			if depth < 2 {
				commands(p, prefix+stem+":", source, depth+1, out)
			}
			continue
		}
		if filepath.Ext(name) != ".md" || name == ".md" {
			continue
		}
		body, _ := read(p)
		key := prefix + stem
		if _, ok := out[key]; !ok {
			out[key] = Command{key, description(body), source}
		}
	}
}
func skills(dir, source string, out map[string]Command) {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !utf8.ValidString(name) {
			continue
		}
		p := join(dir, name)
		m, e := os.Stat(p)
		if e != nil || !m.IsDir() {
			continue
		}
		body, ok := read(join(p, "SKILL.md"))
		if !ok {
			continue
		}
		if _, ok := out[name]; !ok {
			out[name] = Command{name, description(body), source}
		}
	}
}
func List(provider, cwd, home, codexHome string) []Command {
	custom := map[string]Command{}
	var builtins [][2]string
	switch provider {
	case "claude":
		commands(join(cwd, ".claude/commands"), "", "project", 0, custom)
		skills(join(cwd, ".claude/skills"), "project", custom)
		commands(join(home, ".claude/commands"), "", "user", 0, custom)
		skills(join(home, ".claude/skills"), "user", custom)
		builtins = claude_builtins
	case "codex":
		skills(join(cwd, ".codex/skills"), "project", custom)
		skills(join(codexHome, "skills"), "user", custom)
		builtins = codex_builtins
	}
	out := make([]Command, 0, len(builtins)+len(custom))
	for _, b := range builtins {
		out = append(out, Command{b[0], b[1], "builtin"})
	}
	keys := make([]string, 0, len(custom))
	for k := range custom {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, custom[k])
	}
	return out
}
