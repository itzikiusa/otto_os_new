package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/issues"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"otto/internal/secrets"
	"strings"
)

// WorkflowContextHost borrows the same actual issue repository, HTTP client pool
// and credential store as the daemon Issues host. Close workflow calls first.
type WorkflowContextHost struct {
	Issues  *issues.Repository
	Clients *issues.ClientPool
	Secrets secrets.SecretStore
}

func (h *WorkflowContextHost) validate() error {
	if h.Issues == nil || h.Clients == nil || nilInterface(h.Secrets) {
		return fmt.Errorf("workflow context requires actual issue repository, client pool and secrets")
	}
	return nil
}
func scanJiraKey(text string) string {
	for i := 0; i < len(text); i++ {
		if text[i] < 'A' || text[i] > 'Z' || i > 0 && asciiAlnum(text[i-1]) {
			continue
		}
		j := i + 1
		for j < min(i+10, len(text)) && (text[j] >= 'A' && text[j] <= 'Z' || text[j] >= '0' && text[j] <= '9') {
			j++
		}
		if j <= i+1 || j >= len(text) || text[j] != '-' {
			continue
		}
		d := j + 1
		for d < min(j+8, len(text)) && text[d] >= '0' && text[d] <= '9' {
			d++
		}
		if d == j+1 || d < len(text) && asciiAlnum(text[d]) {
			continue
		}
		return text[i:d]
	}
	return ""
}
func ExtractJiraKey(params, input json.RawMessage) string {
	if key, ok := stringSpec(bindingFields(params), "key"); ok && strings.TrimSpace(key) != "" {
		return strings.TrimSpace(key)
	}
	m := bindingFields(input)
	if key, ok := stringSpec(m, "jira_ticket"); ok {
		b := []byte(strings.TrimSpace(key))
		for i, c := range b {
			if c >= 'a' && c <= 'z' {
				b[i] = c - ('a' - 'A')
			}
		}
		if key := scanJiraKey(string(b)); key != "" {
			return key
		}
	}
	for _, field := range []string{"prompt", "msg"} {
		if text, ok := stringSpec(m, field); ok {
			if key := scanJiraKey(text); key != "" {
				return key
			}
		}
	}
	return ""
}
func ResolveJiraAccounts(ctx context.Context, repo *issues.Repository, user string, accountID *string) ([]issues.IssueAccount, error) {
	if accountID != nil && strings.TrimSpace(*accountID) != "" {
		a, e := repo.GetAccount(ctx, strings.TrimSpace(*accountID))
		if e != nil {
			return nil, e
		}
		return []issues.IssueAccount{a}, nil
	}
	filter := func(rows []issues.IssueAccount) []issues.IssueAccount {
		out := []issues.IssueAccount{}
		for _, a := range rows {
			if a.Provider == issues.Jira || a.Provider == issues.Linear {
				out = append(out, a)
			}
		}
		return out
	}
	if rows, e := repo.ListAccounts(ctx, user); e == nil {
		if mine := filter(rows); len(mine) > 0 {
			return mine, nil
		}
	}
	rows, e := repo.ListAllAccounts(ctx)
	if e != nil {
		return nil, e
	}
	all := filter(rows)
	if len(all) == 0 {
		return nil, fmt.Errorf("no Jira account configured")
	}
	return all, nil
}
func RenderIssueMarkdown(i issues.IssueFull) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: %s\n\n- URL: %s\n- Status: %s\n- Type: %s\n", i.Key, i.Summary, i.URL, i.Status, i.IssueType)
	if i.Assignee != nil {
		fmt.Fprintf(&b, "- Assignee: %s\n", i.Assignee.DisplayName)
	}
	if i.Reporter != nil {
		fmt.Fprintf(&b, "- Reporter: %s\n", i.Reporter.DisplayName)
	}
	if i.Priority != nil {
		fmt.Fprintf(&b, "- Priority: %s\n", *i.Priority)
	}
	if len(i.Labels) > 0 {
		fmt.Fprintf(&b, "- Labels: %s\n", strings.Join(i.Labels, ", "))
	}
	if i.Estimate != nil {
		fmt.Fprintf(&b, "- Estimate: %s\n", *i.Estimate)
	}
	b.WriteString("\n## Description\n\n")
	if strings.TrimSpace(i.DescriptionMD) == "" {
		b.WriteString("_No description._\n\n")
	} else {
		b.WriteString(i.DescriptionMD)
		b.WriteString("\n\n")
	}
	fields := []issues.JiraField{}
	for _, f := range i.Fields {
		if strings.TrimSpace(f.Value) != "" {
			fields = append(fields, f)
		}
	}
	if len(fields) > 0 {
		b.WriteString("## Fields\n\n")
		for _, f := range fields {
			fmt.Fprintf(&b, "- **%s**: %s\n", f.Name, f.Value)
		}
		b.WriteByte('\n')
	}
	if len(i.Comments) > 0 {
		b.WriteString("## Comments\n\n")
		for _, c := range i.Comments {
			fmt.Fprintf(&b, "**%s** (%s):\n%s\n\n", c.Author, c.Created, c.BodyMD)
		}
	}
	if len(i.Links) > 0 {
		b.WriteString("## Links\n\n")
		for _, l := range i.Links {
			fmt.Fprintf(&b, "- %s %s — %s (%s, %s)\n", l.Rel, l.Key, l.Summary, l.IssueType, l.Status)
		}
		b.WriteByte('\n')
	}
	if len(i.Attachments) > 0 {
		b.WriteString("## Attachments\n\n")
		for _, a := range i.Attachments {
			fmt.Fprintf(&b, "- %s (%s, %d bytes) — %s\n", a.Filename, a.MIME, a.Size, a.Author)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
func (s *Service) executePrepareContext(ctx context.Context, runID string, node Node, input json.RawMessage, files *RunContextFiles, step int) (json.RawMessage, []string, error) {
	h := s.o.Context
	if h == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: prepare_context (actual issue context host unavailable)")
	}
	key := ExtractJiraKey(node.Params, input)
	jira := orderedjson.New()
	if key == "" {
		jira.Set("found", false)
	} else {
		jira.Set("found", true)
		jira.Set("key", key)
		r, e := s.o.Store.GetRun(ctx, runID)
		if e != nil {
			return nil, nil, e
		}
		wf, e := s.o.Store.DefinitionForRun(ctx, r)
		if e != nil {
			return nil, nil, e
		}
		actor := s.agentActor(ctx, r, wf)
		var accountID *string
		if id, ok := stringSpec(bindingFields(node.Params), "account_id"); ok {
			accountID = &id
		}
		accounts, err := ResolveJiraAccounts(ctx, h.Issues, actor.ID, accountID)
		var issue issues.IssueFull
		if err == nil {
			err = fmt.Errorf("no Jira account could read %s", key)
			for _, account := range accounts {
				token, ok, e := h.Secrets.Get(account.TokenRef)
				if e != nil || !ok {
					err = fmt.Errorf("missing token for issue account %s", account.ID)
				} else {
					issue, err = h.Clients.TrackerForAccount(account, token).GetIssueFull(ctx, key)
				}
				if err == nil {
					break
				}
			}
		}
		if err == nil {
			files.WriteNamed("jira-"+key+".md", RenderIssueMarkdown(issue))
			jira.Set("fetched", true)
			jira.Set("summary", issue.Summary)
			jira.Set("status", issue.Status)
			jira.Set("url", issue.URL)
		} else {
			message := err.Error()
			files.WriteNamed("jira-"+key+".md", fmt.Sprintf("# ⚠ Could not fetch %s\n\n%s\n\nProceed from the prompt/instructions; treat ticket details as UNAVAILABLE.\n", key, message))
			jira.Set("fetched", false)
			jira.Set("error", message)
			var required bool
			_ = json.Unmarshal(bindingFields(node.Params)["require"], &required)
			if required {
				// Source server enables serde_json preserve_order through otto-design.
				// This is the four fixed typed entries inserted above, in source order.
				debug := `{"found": Bool(true), "key": String(` + rustdebug.Quote(key) + `), "fetched": Bool(false), "error": String(` + rustdebug.Quote(message) + `)}`
				return nil, nil, invalid("prepare_context: required Jira fetch failed: " + debug)
			}
		}
	}
	out := orderedjson.New()
	out.Set("jira", jira)
	logs := []string{"prepare_context: jira " + string(encodeRaw(jira))}
	if prompt, ok := stringSpec(bindingFields(node.Params), "prompt"); ok && strings.TrimSpace(prompt) != "" {
		agent, lines, e := s.executeAgentPrompt(ctx, runID, node, input, files, step)
		if e != nil {
			return nil, append(logs, lines...), e
		}
		if fields := objectValue(agent); fields != nil {
			fields.Range(func(k string, v any) bool { out.Set(k, v); return true })
		}
		logs = append(logs, lines...)
		logs = append(logs, "agent phase complete")
	}
	return encodeRaw(out), logs, nil
}
