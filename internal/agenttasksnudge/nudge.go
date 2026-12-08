// Package agenttasksnudge is the single board-task delivery owner. It sends
// literal bracketed-paste prompts through the real session manager only after
// source provider, process-lifetime, TUI, approval and defer gates pass.
package agenttasksnudge

import (
	"otto/internal/sessionmodel"
	"otto/internal/sessionnested"
	"strings"
	"time"
	"unicode"
)

const Tick = 15 * time.Second
const IdleTick = 300 * time.Second
const MaxDefer = 120 * time.Second
const UptimeFloor = 10 * time.Second
const TUISettle = 600 * time.Millisecond

func tickAfter(pending bool) time.Duration {
	if pending {
		return Tick
	}
	return IdleTick
}
func NudgeText(title string, description *string) string {
	desc := ""
	if description != nil {
		if d := strings.TrimSpace(*description); d != "" {
			desc = " " + d
		}
	}
	return "Otto board: new task — \"" + title + "\"." + desc + " Add it to your task list and do it next."
}
func SanitizePromptText(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch r {
		case '\n', '\t', '\r':
			out.WriteByte(' ')
		default:
			if !unicode.IsControl(r) {
				out.WriteRune(r)
			}
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}
func Nudgeable(s sessionmodel.Session) bool {
	if s.Kind != sessionmodel.Agent {
		return false
	}
	switch sessionnested.EffectiveProvider(s) {
	case "claude", "codex":
		return true
	}
	return false
}
func NestedAgentAlive(s sessionmodel.Session, pid *uint32, table []sessionnested.ProcInfo) bool {
	switch s.Provider {
	case "claude", "codex":
		return true
	}
	expected, ok := sessionnested.NestedProvider(s)
	if !ok || pid == nil {
		return false
	}
	_, found, ok := sessionnested.FindNestedAgent(*pid, table)
	return ok && expected == found
}
func LooksLikePermissionPrompt(screenLower string) bool {
	for _, n := range []string{"do you want to proceed", "do you want to allow", "allow this command", "yes, allow", "yes, and don't ask again", "approve this command", "allow codex to", "(y/n)", "[y/n]", "esc to cancel"} {
		if strings.Contains(screenLower, n) {
			return true
		}
	}
	return false
}
