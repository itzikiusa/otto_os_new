package product

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"unicode"
)

type contextKey struct{ StoryID, UpdatedAt string }
type InjectSection struct {
	Heading string `json:"heading"`
	Body    string `json:"body"`
}
type InjectBundle struct {
	Markdown string          `json:"markdown"`
	Sections []InjectSection `json:"sections"`
}

func (s *Service) BuildInjectBundle(ctx context.Context, id string) (InjectBundle, error) {
	story, e := s.repo.GetStory(ctx, id)
	if e != nil {
		return InjectBundle{}, e
	}
	sections := []InjectSection{}
	allVersions, e := s.repo.ListVersions(ctx, id)
	if e != nil {
		return InjectBundle{}, e
	}
	version, e := s.BestContentVersion(ctx, id)
	if e != nil {
		return InjectBundle{}, e
	}
	if version != nil && strings.TrimSpace(version.BodyMD) != "" {
		sections = append(sections, InjectSection{Heading: "Story", Body: "# " + story.Title + "\n\n" + strings.TrimSpace(version.BodyMD)})
	}
	analyses, e := s.repo.ListAnalyses(ctx, id)
	if e != nil {
		return InjectBundle{}, e
	}
	if len(analyses) > 0 {
		summary := strings.TrimSpace(analyses[0].Summary)
		if summary != "" {
			sections = append(sections, InjectSection{Heading: "Analysis Summary", Body: summary})
		}
	}
	questions, e := s.repo.ListQuestions(ctx, id)
	if e != nil {
		return InjectBundle{}, e
	}
	var body strings.Builder
	answered := false
	for _, q := range questions {
		if q.Status == "answered" {
			answered = true
			answer := ""
			if q.Answer != nil {
				answer = strings.TrimSpace(*q.Answer)
			}
			fmt.Fprintf(&body, "**Q:** %s\n**A:** %s\n\n", strings.TrimSpace(q.Text), answer)
		}
	}
	if answered {
		sections = append(sections, InjectSection{Heading: "Answered Questions", Body: strings.TrimRightFunc(body.String(), unicode.IsSpace)})
	}
	runs, e := s.repo.ListTestcaseRuns(ctx, id)
	if e != nil {
		return InjectBundle{}, e
	}
	if len(runs) > 0 {
		cases, e := s.repo.ListTestcases(ctx, runs[0].ID)
		if e != nil {
			return InjectBundle{}, e
		}
		approved := []productrepo.ProductTestcase{}
		for _, c := range cases {
			if c.Status == "approved" {
				approved = append(approved, c)
			}
		}
		if len(approved) > 0 {
			sections = append(sections, InjectSection{Heading: "Approved Test Cases", Body: RenderTestcasesMarkdown(story.Title, approved)})
		}
	}
	learnings, e := s.repo.ListLearnings(ctx, true)
	if e != nil {
		return InjectBundle{}, e
	}
	body.Reset()
	for _, group := range [][2]string{{"pattern", "### Patterns to follow\n\n"}, {"avoid", "### Cases to avoid\n\n"}} {
		found := false
		for _, l := range learnings {
			if l.Kind == group[0] {
				if !found {
					found = true
					body.WriteString(group[1])
				}
				fmt.Fprintf(&body, "**%s**\n\n%s\n\n", l.Title, strings.TrimSpace(l.Body))
			}
		}
	}
	if text := strings.TrimRightFunc(body.String(), unicode.IsSpace); text != "" {
		sections = append(sections, InjectSection{Heading: "Relevant Learnings", Body: text})
	}
	for _, p := range allVersions {
		if p.Kind == "plan" {
			v, e := s.repo.GetVersion(ctx, p.ID)
			if e != nil {
				return InjectBundle{}, e
			}
			if text := strings.TrimSpace(v.BodyMD); text != "" {
				sections = append(sections, InjectSection{Heading: "Implementation Plan", Body: text})
			}
			break
		}
	}
	parts := []string{fmt.Sprintf("Context bundle for story %s (%s) — refined picture for implementation.", story.Title, story.SourceKey)}
	for _, section := range sections {
		parts = append(parts, "## "+section.Heading+"\n\n"+section.Body)
	}
	return InjectBundle{Markdown: strings.Join(parts, "\n\n"), Sections: sections}, nil
}
func (s *Service) BuildAgentContext(ctx context.Context, id string, focus *string) (string, error) {
	story, e := s.repo.GetStory(ctx, id)
	if e != nil {
		return "", e
	}
	version, e := s.BestContentVersion(ctx, id)
	if e != nil {
		return "", e
	}
	body := ""
	if version != nil {
		body = version.BodyMD
	}
	var doc strings.Builder
	fmt.Fprintf(&doc, "# %s\nSource: %s `%s`  \nURL: %s  \nStage: %s\n\n", story.Title, story.SourceKind, story.SourceKey, story.URL, story.Stage)
	if focus != nil && strings.TrimSpace(*focus) != "" {
		doc.WriteString("## FOCUS — pay special attention to:\n")
		doc.WriteString(strings.TrimSpace(*focus))
		doc.WriteString("\n\n")
	}
	doc.WriteString("## Story\n\n")
	if strings.TrimSpace(body) != "" {
		doc.WriteString(strings.TrimSpace(body))
	} else {
		doc.WriteString("*(no story body available)*")
	}
	doc.WriteString("\n\n")
	if story.SourceKind == "jira" {
		key := contextKey{story.ID, story.UpdatedAt.RFC3339()}
		s.contextMu.Lock()
		section, hit := s.contextCache[key]
		s.contextMu.Unlock()
		if !hit {
			account, e := s.issues.GetAccount(ctx, story.AccountID)
			if e == nil {
				token, e := s.accountToken(account)
				if e == nil {
					full, e := issues.NewTrackerForAccount(account, token).GetIssueFull(ctx, story.SourceKey)
					if e != nil {
						slog.Warn("build_agent_context: get_issue_full failed", "error", e)
					} else {
						section = renderJiraContext(full)
						hit = true
					}
				}
			}
			if hit {
				s.contextMu.Lock()
				if len(s.contextCache) >= 64 {
					for old := range s.contextCache {
						delete(s.contextCache, old)
						break
					}
				}
				if s.contextCache == nil {
					s.contextCache = make(map[contextKey]string)
				}
				s.contextCache[key] = section
				s.contextMu.Unlock()
			}
		}
		if hit {
			doc.WriteString(section)
		}
	}
	learnings, e := s.repo.ListLearnings(ctx, true)
	if e == nil && len(learnings) > 0 {
		doc.WriteString("## Learnings\n\n")
		for _, l := range learnings {
			fmt.Fprintf(&doc, "### [%s] %s\n\n%s\n\n", l.Kind, l.Title, strings.TrimSpace(l.Body))
		}
	}
	transcripts, e := s.repo.ListTranscripts(ctx, id)
	if e == nil && len(transcripts) > 0 {
		doc.WriteString("## Transcripts\n\n")
		for _, t := range transcripts {
			heading := t.Title
			if heading == "" {
				heading = "(untitled)"
			}
			fmt.Fprintf(&doc, "### %s\n\n%s\n\n", heading, strings.TrimSpace(t.Body))
		}
	}
	return doc.String(), nil
}
func renderJiraContext(full issues.IssueFull) string {
	var s strings.Builder
	s.WriteString("## Full Jira context\n\n")
	fmt.Fprintf(&s, "**Status:** %s  \n", full.Status)
	if full.Assignee != nil {
		fmt.Fprintf(&s, "**Assignee:** %s  \n", full.Assignee.DisplayName)
	}
	if full.Reporter != nil {
		fmt.Fprintf(&s, "**Reporter:** %s  \n", full.Reporter.DisplayName)
	}
	if full.Priority != nil {
		fmt.Fprintf(&s, "**Priority:** %s  \n", *full.Priority)
	}
	if len(full.Labels) > 0 {
		fmt.Fprintf(&s, "**Labels:** %s  \n", strings.Join(full.Labels, ", "))
	}
	s.WriteByte('\n')
	fields := []issues.JiraField{}
	for _, f := range full.Fields {
		if strings.TrimSpace(f.Value) != "" {
			fields = append(fields, f)
		}
	}
	if len(fields) > 0 {
		s.WriteString("### Fields\n\n| Field | Value |\n|---|---|\n")
		for _, f := range fields[:min(len(fields), 50)] {
			value := strings.ReplaceAll(strings.ReplaceAll(f.Value, "|", `\|`), "\n", " ")
			fmt.Fprintf(&s, "| %s | %s |\n", f.Name, value)
		}
		s.WriteByte('\n')
	}
	if len(full.Links) > 0 {
		s.WriteString("### Linked issues\n\n")
		for _, l := range full.Links {
			fmt.Fprintf(&s, "- **%s** %s — %s *(%s)*\n", l.Rel, l.Key, l.Summary, l.Status)
		}
		s.WriteByte('\n')
	}
	if len(full.Comments) > 0 {
		s.WriteString("### Comments\n\n")
		start := max(len(full.Comments)-20, 0)
		for _, c := range full.Comments[start:] {
			fmt.Fprintf(&s, "**%s** (%s):\n%s\n\n", c.Author, c.Created, c.BodyMD)
		}
	}
	if len(full.History) > 0 {
		s.WriteString("### Change history\n\n")
		start := max(len(full.History)-20, 0)
		for _, entry := range full.History[start:] {
			for _, item := range entry.Items {
				fmt.Fprintf(&s, "- %s changed **%s**: `%s` → `%s` (%s)\n", entry.Author, item.Field, item.From, item.To, entry.Created)
			}
		}
		s.WriteByte('\n')
	}
	if len(full.Attachments) > 0 {
		s.WriteString("### Attachments\n\n")
		for _, a := range full.Attachments {
			fmt.Fprintf(&s, "- %s · %s · %d bytes\n", a.Filename, a.MIME, a.Size)
		}
		s.WriteByte('\n')
	}
	return s.String()
}
