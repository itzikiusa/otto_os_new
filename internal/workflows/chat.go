package workflows

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

const AckPrefix = "🚀 Started workflow"

type WfControl string

const (
	ControlStatus WfControl = "status"
	ControlSkip   WfControl = "skip"
	ControlAbort  WfControl = "abort"
	ControlHelp   WfControl = "help"
)

type controlOp struct {
	kind                 WfControl
	synonyms             []string
	description, example string
}

var controlOps = []controlOp{
	{ControlStatus, []string{"status", "status?", "progress", "update", "how's it going", "hows it going", "where are we", "what's the status", "whats the status", "?"}, "current step + progress", "`status` or `progress`"},
	{ControlSkip, []string{"skip", "skip step", "skip stage", "skip this", "skip this step", "skip it", "next", "move on"}, "skip the current step and continue", "`skip` or `next`"},
	{ControlAbort, []string{"abort", "cancel", "stop", "halt", "kill", "terminate", "cancel run", "stop run", "kill it", "abort run"}, "cancel the run and stop its agents", "`abort` or `cancel`"},
	{ControlHelp, []string{"help", "commands", "usage", "options", "what can you do", "how do i", "?help", "h"}, "this guide", "`help`"},
}

func chatLower(s string) string { return cases.Lower(language.Und).String(s) }
func IsOwnAck(s string) bool    { return strings.HasPrefix(s, AckPrefix) }
func ShortID(s string) string {
	r := []rune(s)
	if len(r) > 6 {
		r = r[len(r)-6:]
	}
	return string(r)
}
func ParseWFControl(s string) (WfControl, bool) {
	s = strings.Join(strings.Fields(chatLower(StripSlackTokens(s))), " ")
	if len([]rune(s)) > 48 || s == "" {
		return "", false
	}
	for _, op := range controlOps {
		for _, syn := range op.synonyms {
			if s == syn || strings.HasPrefix(s, syn+" ") {
				return op.kind, true
			}
		}
	}
	return "", false
}
func WFControlsHelp() string {
	s := "🛠 *Otto workflow commands*\n\n*1. Start a workflow* — post this (edit the fields):\n```\n" + wfTriggerTemplate + "\n```\n" + wfTriggerFieldNotes + "\n\n*2. Control a running workflow* — reply in the run's thread:\n"
	for _, op := range controlOps {
		others := []string{}
		for _, syn := range op.synonyms {
			if syn != string(op.kind) && len(others) < 4 {
				others = append(others, syn)
			}
		}
		also := ""
		if len(others) > 0 {
			also = " (also: " + strings.Join(others, ", ") + ")"
		}
		s += fmt.Sprintf("• *%s* — %s · e.g. %s%s\n", op.kind, op.description, op.example, also)
	}
	return strings.TrimRightFunc(s, unicode.IsSpace)
}

// StripSlackTokens removes actual Slack tokens before its single entity pass.
// Escaped literal angle brackets therefore never become tokens.
func StripSlackTokens(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '<' {
			if j := strings.IndexByte(s[i:], '>'); j >= 0 {
				inner := s[i+1 : i+j]
				if !strings.HasPrefix(inner, "@") && !strings.HasPrefix(inner, "#") && !strings.HasPrefix(inner, "!") {
					if p := strings.IndexByte(inner, '|'); p >= 0 {
						inner = inner[p+1:]
					}
					b.WriteString(inner)
				}
				i += j + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(b.String())
}

type WorkflowCommand struct {
	Name, Msg                                                      string
	JiraTicket, WorkingDirectory, Branch, PR, PRBranch, BranchNote *string
	RelevantInfo, Goals                                            []string
	Raw                                                            string
}

func FindJiraKey(s string) *string {
	for i := 0; i < len(s); {
		if s[i] < 'A' || s[i] > 'Z' {
			i++
			continue
		}
		start := i
		for i < len(s) && s[i] >= 'A' && s[i] <= 'Z' {
			i++
		}
		if i < len(s) && s[i] == '-' {
			j := i + 1
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			if j > i+1 && (j == len(s) || !asciiAlnum(s[j])) {
				v := s[start:j]
				return &v
			}
		}
	}
	return nil
}
func asciiAlnum(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}
func ResolveJiraKey(value *string, raw string) *string {
	if value == nil {
		return nil
	}
	if k := FindJiraKey(*value); k != nil {
		return k
	}
	parts := strings.Split(raw, "/browse/")
	if len(parts) > 1 {
		if k := FindJiraKey(parts[1]); k != nil {
			return k
		}
	}
	return value
}
func SplitBranchFields(branch, jira *string) (base, prBranch, note *string) {
	if branch == nil {
		return
	}
	if jira == nil || strings.TrimSpace(*jira) == "" || !strings.Contains(chatLower(*branch), chatLower(strings.TrimSpace(*jira))) {
		return branch, nil, nil
	}
	n := fmt.Sprintf("`Branch: %s` names the ticket, so it is the PR's SOURCE branch, not the base it merges into — using it to pick the PR and detecting the base from the PR itself. Put the destination (e.g. `develop`) in `Branch:`, or name the PR with `PR: <number>`.", *branch)
	return nil, branch, &n
}
func ParseWorkflowCommand(text string) *WorkflowCommand {
	clean := StripSlackTokens(text)
	if !strings.Contains(chatLower(clean), "action:") {
		return nil
	}
	fields := map[string]string{}
	goals := []string{}
	current := ""
	for _, raw := range strings.Split(clean, "\n") {
		line := strings.TrimSpace(raw)
		if current == "goals" && line != "" {
			r := []rune(line)
			if r[0] == '-' || r[0] == '*' || r[0] == '•' {
				g := strings.TrimSpace(string(r[1:]))
				if g != "" {
					goals = append(goals, g)
				}
				continue
			}
		}
		if label, val, ok := strings.Cut(line, ":"); ok {
			key := chatLower(strings.TrimSpace(label))
			valid := key != "" && len(key) <= 24
			for _, r := range key {
				if !unicode.IsLetter(r) && !unicode.Is(unicode.Other_Alphabetic, r) && r != ' ' && r != '_' {
					valid = false
				}
			}
			if valid {
				current = key
				val = strings.TrimSpace(val)
				if key == "goals" {
					for _, g := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ';' }) {
						if g = strings.TrimSpace(g); g != "" {
							goals = append(goals, g)
						}
					}
				} else {
					fields[key] = val
				}
				continue
			}
		}
		if line == "" {
			current = ""
		}
	}
	if chatLower(fields["action"]) != "workflow" || strings.TrimSpace(fields["name"]) == "" {
		return nil
	}
	pick := func(keys ...string) *string {
		for _, k := range keys {
			if v, ok := fields[k]; ok {
				if strings.TrimSpace(v) == "" {
					return nil
				}
				return &v
			}
		}
		return nil
	}
	jira := ResolveJiraKey(pick("jira ticket", "jira", "jira_ticket", "ticket"), text)
	branch := pick("branch", "base", "base branch", "base_branch")
	if branch != nil {
		v, _, _ := strings.Cut(*branch, ",")
		v = strings.TrimSpace(v)
		branch = nil
		if v != "" {
			branch = &v
		}
	}
	base, rescued, note := SplitBranchFields(branch, jira)
	prbranch := pick("pr branch", "source", "source branch", "feature branch")
	if prbranch == nil {
		prbranch = rescued
	}
	msg := ""
	if p := pick("msg", "message"); p != nil {
		msg = *p
	}
	relevant := []string{}
	if p := pick("relevant info", "relevant_info", "relevant"); p != nil {
		for _, v := range strings.Split(*p, ",") {
			if v = strings.TrimSpace(v); v != "" {
				relevant = append(relevant, v)
			}
		}
	}
	return &WorkflowCommand{Name: fields["name"], Msg: msg, JiraTicket: jira, WorkingDirectory: pick("working directory", "working dir", "workdir", "cwd"), Branch: base, PR: pick("pr", "prs", "pull request", "pull_request", "pr number"), PRBranch: prbranch, BranchNote: note, RelevantInfo: relevant, Goals: goals, Raw: text}
}

type RunCommand struct {
	Name, Prompt string
	Explicit     bool
}

func ParseRunCommand(text string) *RunCommand {
	s := strings.TrimLeftFunc(StripSlackTokens(text), unicode.IsSpace)
	lower := chatLower(s)
	for _, kw := range []struct {
		s        string
		explicit bool
	}{{"run workflow", true}, {"workflow", true}, {"run", false}} {
		if !strings.HasPrefix(lower, kw.s) || len(s) <= len(kw.s) {
			continue
		}
		r := []rune(s[len(kw.s):])
		if len(r) == 0 || !unicode.IsSpace(r[0]) {
			continue
		}
		rest := strings.TrimLeftFunc(s[len(kw.s):], unicode.IsSpace)
		first, tail, _ := strings.Cut(rest, "\n")
		name, prompt, ok := strings.Cut(first, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil
		}
		prompt = strings.TrimLeftFunc(prompt, unicode.IsSpace)
		if tail != "" {
			if prompt != "" {
				prompt += "\n"
			}
			prompt += tail
		}
		return &RunCommand{name, prompt, kw.explicit}
	}
	return nil
}
func bindingFields(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	return m
}
func stringSpec(m map[string]json.RawMessage, key string) (string, bool) {
	raw := m[key]
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}
func BindingMatches(spec json.RawMessage, channel, chat string, thread *string, hasMention bool) bool {
	m := bindingFields(spec)
	c, ok := stringSpec(m, "channel")
	if !ok || c != channel {
		return false
	}
	c, ok = stringSpec(m, "chat")
	if !ok || c != chat {
		return false
	}
	if pin, ok := stringSpec(m, "thread"); ok && (thread == nil || *thread != pin) {
		return false
	}
	var mention bool
	_ = json.Unmarshal(m["mention_only"], &mention)
	return !mention || hasMention
}

// BindingCandidates only ranks preselected triggers. The runtime must check
// each owning workflow's workspace before starting anything.
func BindingCandidates(triggers []WorkflowTrigger, channel, chat string, thread *string, mention bool) []WorkflowTrigger {
	out := []WorkflowTrigger{}
	for _, t := range triggers {
		if BindingMatches(t.Spec, channel, chat, thread, mention) {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		_, a := stringSpec(bindingFields(out[i].Spec), "thread")
		_, b := stringSpec(bindingFields(out[j].Spec), "thread")
		return a && !b
	})
	return out
}
func SameThreadRun(thread, runThread *string, sameWorkflow bool) bool {
	return thread != nil && sameWorkflow && runThread != nil && *thread == *runThread
}
func AbortReply(short string, revision *int64, err error) string {
	if err != nil {
		return fmt.Sprintf("⚠️ Couldn’t abort run `%s`: %s. Use Cancel in Otto.", short, err)
	}
	if revision != nil {
		return fmt.Sprintf("🛑 Aborting run `%s` — stopping its agents.", short)
	}
	return fmt.Sprintf("Run `%s` already finished — nothing to abort.", short)
}
