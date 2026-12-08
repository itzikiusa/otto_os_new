// Package orchestrator owns fresh Claude PTY turns and source plan primitives.
package orchestrator

import (
	"strings"
	"unicode"
)

type TurnMode uint8

const (
	FullTools TurnMode = iota
	Untrusted
)
const untrustedDeniedTools = "Bash,BashOutput,KillShell,Edit,MultiEdit,Write,NotebookEdit,Read,Glob,Grep,WebFetch,WebSearch,Task,Agent,Skill,SlashCommand"

func TurnArgs(sessionID string, model *string, mode TurnMode) []string {
	args := []string{"--session-id", sessionID, "--dangerously-skip-permissions"}
	if mode == Untrusted {
		args = append(args, "--tools", "", "--disallowedTools", untrustedDeniedTools, "--strict-mcp-config")
	}
	if model != nil {
		if value := strings.TrimSpace(*model); value != "" {
			args = append(args, "--model", value)
		}
	}
	return args
}

// SanitizePaste keeps LF/tab while removing controls that can escape a
// bracketed paste and turn untrusted prompt text into interactive keystrokes.
func SanitizePaste(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}
