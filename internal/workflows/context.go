package workflows

import (
	"bytes"
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"strings"
)

const (
	RunBriefFile     = "run-brief.md"
	InstructionsFile = "instructions.md"
	PromptFile       = "prompt.md"
	FinalOutputFile  = "final-output.md"
	OutputJSONCap    = 5 * 1024 * 1024
)

func IsUtilityKind(k string) bool {
	switch k {
	case "manual_trigger", "log", "delay", "channel_notify", "budget_gate", "human_approval":
		return true
	}
	return false
}

type RepoEntry struct {
	Repo     string  `json:"repo"`
	RepoID   *string `json:"repo_id,omitempty"`
	RepoName *string `json:"repo_name,omitempty"`
	Kind     string  `json:"type"`
	Name     string  `json:"name"`
	Source   *string `json:"source,omitempty"`
	Worktree *string `json:"worktree,omitempty"`
	Base     *string `json:"base,omitempty"`
	Error    *string `json:"error,omitempty"`
}

func ParseRepoEntries(raw json.RawMessage) []RepoEntry {
	var items []json.RawMessage
	_ = json.Unmarshal(raw, &items)
	out := []RepoEntry{}
	for _, item := range items {
		m := bindingFields(item)
		get := func(k string) *string {
			s, ok := stringSpec(m, k)
			s = strings.TrimSpace(s)
			if !ok || s == "" {
				return nil
			}
			return &s
		}
		r, n := get("repo"), get("name")
		if r == nil || n == nil {
			continue
		}
		kind := "worktree"
		if k := get("type"); k != nil {
			kind = *k
		}
		out = append(out, RepoEntry{Repo: *r, Name: *n, Kind: kind, RepoID: get("repo_id"), RepoName: get("repo_name"), Source: get("source"), Worktree: get("worktree"), Base: get("base")})
	}
	return out
}
func AllDeclaredErrored(entries []RepoEntry) *string {
	if len(entries) == 0 {
		return nil
	}
	reasons := []string{}
	for _, e := range entries {
		if e.Error == nil {
			return nil
		}
		reasons = append(reasons, e.Repo+": "+*e.Error)
	}
	s := strings.Join(reasons, "; ")
	return &s
}
func EntryToTarget(e RepoEntry) json.RawMessage {
	type target struct {
		RepoID   *string `json:"repo_id,omitempty"`
		Worktree *string `json:"worktree,omitempty"`
		Base     *string `json:"base,omitempty"`
	}
	b, _ := orderedjson.Marshal(target{e.RepoID, e.Worktree, e.Base})
	return b
}
func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range chatLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 40 {
		s = s[:40]
	}
	s = strings.Trim(s, "-")
	if s == "" {
		s = "step"
	}
	return s
}
func StepBaseName(n int, name string, iter *uint64, inner *int) string {
	s := fmt.Sprintf("step%d-%s", n, Slug(name))
	if inner != nil {
		s += fmt.Sprintf("-%d", *inner)
	}
	if iter != nil {
		s += fmt.Sprintf("-iter%d", *iter)
	}
	return s
}

type ContextStep struct{ Name, Kind string }

func RenderBrief(name, desc, runID string, input json.RawMessage, repos []RepoEntry, steps []ContextStep, hasInstructions, hasPrompt bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Workflow run: %s\n\n", name)
	if desc = strings.TrimSpace(desc); desc != "" {
		b.WriteString(desc + "\n\n")
	}
	fmt.Fprintf(&b, "- Run id: `%s`\n", runID)
	m := bindingFields(input)
	if v, ok := stringSpec(m, "trigger"); ok {
		b.WriteString("- Trigger: " + v + "\n")
	}
	b.WriteByte('\n')
	var mission strings.Builder
	prompt, _ := stringSpec(m, "prompt")
	prompt = strings.TrimSpace(prompt)
	for _, f := range []struct{ key, label string }{{"msg", "Message"}, {"prompt", "Prompt"}, {"jira_ticket", "Jira ticket"}} {
		v, ok := stringSpec(m, f.key)
		v = strings.TrimSpace(v)
		if ok && v != "" && !(f.key == "msg" && v == prompt) {
			fmt.Fprintf(&mission, "- **%s:** %s\n", f.label, v)
		}
	}
	for _, f := range []struct{ key, label string }{{"goals", "Goals"}, {"relevant_info", "Relevant info"}} {
		var items []json.RawMessage
		_ = json.Unmarshal(m[f.key], &items)
		strs := []string{}
		for _, raw := range items {
			if len(raw) > 0 && raw[0] == '"' {
				var s string
				if json.Unmarshal(raw, &s) == nil {
					strs = append(strs, s)
				}
			}
		}
		if len(strs) > 0 {
			fmt.Fprintf(&mission, "- **%s:**\n", f.label)
			for _, s := range strs {
				mission.WriteString("  - " + s + "\n")
			}
		}
	}
	if mission.Len() > 0 {
		b.WriteString("## Mission\n\n" + mission.String() + "\n")
	}
	b.WriteString("## Repos & branches\n\n")
	if len(repos) == 0 {
		b.WriteString("_No repos declared for this run._\n\n")
	} else {
		b.WriteString("| repo | type | work | source | worktree |\n|---|---|---|---|---|\n")
		for _, e := range repos {
			source := "(auto)"
			if e.Source != nil {
				source = *e.Source
			} else if e.Base != nil {
				source = *e.Base
			}
			wt := "-"
			if e.Worktree != nil {
				wt = *e.Worktree
			}
			status := ""
			if e.Error != nil {
				status = " ⚠ " + *e.Error
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s%s |\n", e.Repo, e.Kind, e.Name, source, wt, status)
		}
		b.WriteString("\nThe machine-readable version of this table is `repos.json` in this directory — it is kept up to date as the run progresses and is the authoritative list.\n\n")
	}
	if len(steps) > 0 {
		b.WriteString("## Planned steps\n\n")
		for i, s := range steps {
			fmt.Fprintf(&b, "%d. %s (%s)\n", i+1, s.Name, s.Kind)
		}
		b.WriteByte('\n')
	}
	b.WriteString("## How to use this directory\n\n")
	if hasInstructions {
		b.WriteString("- `instructions.md` — standing instructions for this workflow; follow them **by the letter** in every step.\n")
	}
	if hasPrompt {
		b.WriteString("- `prompt.md` — the ask that started this run.\n")
	}
	b.WriteString("- This file (`run-brief.md`) is the run's mission brief.\n")
	if len(repos) > 0 {
		b.WriteString("- `repos.json` — machine-readable registry of every repo/branch/worktree in play.\n")
	}
	b.WriteString("- Each finished step leaves `step{N}-{name}.md` (its handoff summary) and `step{N}-{name}.output.json` (its raw output). Loop iterations add `-iter{X}`.\n- Read the prior step files you need before starting your own work — they are complete, unlike any inline excerpt in your prompt.\n- Before you finish, write YOUR step's `.md` file (the exact path is given in your prompt): what you did/found/changed, files touched, decisions, and anything the next step needs.\n")
	return b.String()
}
func prettyValue(raw json.RawMessage) string {
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return ""
	}
	compact, e := orderedjson.Marshal(v)
	if e != nil {
		return ""
	}
	var b bytes.Buffer
	if json.Indent(&b, compact, "", "  ") != nil {
		return ""
	}
	return b.String()
}
func RenderStepMD(kind, name string, out json.RawMessage, logs []string, err *string) string {
	md := fmt.Sprintf("# %s (%s)\n\n", name, kind)
	if err != nil {
		md += "## Error\n\n" + *err + "\n\n"
	}
	if len(logs) > 0 {
		md += "## Logs\n\n"
		for _, l := range logs {
			md += "- " + l + "\n"
		}
		md += "\n"
	}
	if len(out) > 0 && string(bytes.TrimSpace(out)) != "null" {
		md += "## Output\n\n"
		m := bindingFields(out)
		if reply, ok := stringSpec(m, "reply"); ok {
			md += reply + "\n\n"
			delete(m, "reply")
			if len(m) > 0 { // Preserve original object order while dropping only the reply key.
				rest := removeReply(out)
				md += "```json\n" + prettyValue(rest) + "\n```\n"
			}
		} else {
			md += "```json\n" + prettyValue(out) + "\n```\n"
		}
	}
	return md
}
func removeReply(raw json.RawMessage) json.RawMessage {
	var pairs []struct {
		k string
		v json.RawMessage
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	_, _ = d.Token()
	for d.More() {
		k, _ := d.Token()
		var v json.RawMessage
		_ = d.Decode(&v)
		if k.(string) != "reply" {
			pairs = append(pairs, struct {
				k string
				v json.RawMessage
			}{k.(string), v})
		}
	}
	var b bytes.Buffer
	b.WriteByte('{')
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := orderedjson.Marshal(p.k)
		b.Write(k)
		b.WriteByte(':')
		b.Write(p.v)
	}
	b.WriteByte('}')
	return b.Bytes()
}
func AgentPreamble(dir string, instructions, prompt, repos bool, prior []string, ownMD string) string {
	p := "(none yet — you are the first step)"
	if len(prior) > 0 {
		p = strings.Join(prior, ", ")
	}
	md := "[workflow context]\nContext directory: " + dir + "\nRead, in order:\n"
	if instructions {
		md += "- instructions.md — standing instructions for this workflow; follow them **by the letter** in every step.\n"
	}
	if prompt {
		md += "- prompt.md — the ask that started this run.\n"
	}
	md += "- run-brief.md — the run's mission, goals, and the repos/branches (source and destination) it operates on.\n"
	if repos {
		md += "- repos.json — machine-readable list of every repo/branch/worktree in play.\n"
	}
	return md + "- Prior step summaries: " + p + "\nRead the files you need before starting.\n\n[your handoff — required]\nWhen finished, write a complete summary of what you did/found/changed (files touched, decisions, anything the next step needs) to: " + dir + "/" + ownMD + "\n(the engine treats this file as your done signal — write it once, at the very end, after every sub-agent or background task you started has reported back)\n\n"
}

// MergePublishedRefs updates only this run's file-backed registry. It does not
// resolve or modify a repository; actual isolation belongs to the Git host.
func MergePublishedRefs(files *RunContextFiles, out json.RawMessage) {
	merge := func(raw json.RawMessage) {
		m := bindingFields(raw)
		rid, ok := stringSpec(m, "repo_id")
		if !ok || strings.TrimSpace(rid) == "" {
			return
		}
		var base, worktree *string
		if s, ok := stringSpec(m, "base"); ok {
			base = &s
		}
		if s, ok := stringSpec(m, "worktree"); ok {
			worktree = &s
		}
		files.MergePublished(rid, base, worktree)
	}
	merge(out)
	var entries []json.RawMessage
	_ = json.Unmarshal(bindingFields(out)["repos"], &entries)
	for _, v := range entries {
		merge(v)
	}
}
