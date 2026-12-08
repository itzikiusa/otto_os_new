// Package prdraft shares the source Git PR prompt and reply rules with actual
// workflow and HTTP hosts. It never fabricates an agent reply or publishes a PR.
package prdraft

import (
	"fmt"
	"otto/internal/skillinline"
	"otto/internal/textutil"
	"strings"
)

const MaxDiff = 40000

func JiraKeyFromBranch(branch string) string {
	for i := 0; i < len(branch); {
		if branch[i] < 'A' || branch[i] > 'Z' {
			i++
			continue
		}
		start := i
		for i < len(branch) && branch[i] >= 'A' && branch[i] <= 'Z' {
			i++
		}
		if i < len(branch) && branch[i] == '-' {
			j := i + 1
			for j < len(branch) && branch[j] >= '0' && branch[j] <= '9' {
				j++
			}
			if j > i+1 {
				return branch[start:j]
			}
		}
	}
	return ""
}
func EnsureJiraInSubject(subject, key string) string {
	if strings.Contains(subject, key) {
		return subject
	}
	return key + " " + subject
}
func EnsureJiraInCommit(message, key string) string {
	if subject, rest, ok := strings.Cut(message, "\n"); ok {
		return EnsureJiraInSubject(subject, key) + "\n" + rest
	}
	return EnsureJiraInSubject(message, key)
}
func ComposePrompt(skill, base string) string { return skillinline.Compose(skill, base) }
func ParsePRDraft(text, fallback string) (string, string) {
	field := func(v any, k string) string {
		m, ok := v.(map[string]any)
		if !ok {
			return ""
		}
		s, _ := m[k].(string)
		return strings.TrimSpace(s)
	}
	if v, ok := textutil.ExtractJSONWhere(text, func(v any) bool { return field(v, "title") != "" || field(v, "description") != "" }); ok {
		title := field(v, "title")
		if title == "" {
			title = fallback
		}
		return title, field(v, "description")
	}
	return fallback, strings.TrimSpace(text)
}
func NoPRChangesMessage(source, base string, uncommitted bool) string {
	if uncommitted {
		return fmt.Sprintf("no commits between '%s' and '%s' — your changes are not committed yet. Commit your changes first: the PR includes commits only", source, base)
	}
	return fmt.Sprintf("no changes between '%s' and '%s'", source, base)
}

// BuildPrompt receives the real capped Git diff. Its byte-boundary slice has no
// ellipsis: source uses a separate truncation notice before the DIFF section.
func BuildPrompt(source, base, diff, skill string) string {
	trunc := ""
	if len(diff) > MaxDiff {
		trunc = "(diff truncated for brevity)\n\n"
		diff = textutil.ClipBytesOnCharBoundary(diff, MaxDiff)
	}
	jira := ""
	if key := JiraKeyFromBranch(source); key != "" {
		jira = fmt.Sprintf("This branch is for Jira issue %s. Use `%s` as the PR title prefix (e.g. `%s <summary>`); do NOT put the key, a Jira link, or a Jira hostname anywhere in the description body.\n", key, key, key)
	}
	basePrompt := fmt.Sprintf("You are preparing a pull request from branch `%s` into `%s`. Based ONLY on the diff below, write:\n- a concise, imperative PR title (max ~72 chars, no trailing period)\n- a clear PR description in Markdown: a one-line summary, then a \"What changed\" bullet list, then \"Testing\" notes if any are evident from the diff.\n%sReply with ONLY a JSON object, no prose and no markdown fence: {\"title\": \"...\", \"description\": \"...\"}.\n\n%sDIFF:\n%s", source, base, jira, trunc, diff)
	return ComposePrompt(skill, basePrompt)
}
