package issues

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"sort"
	"strings"
	"time"
)

type jiraTypeMeta struct {
	id, name string
	subtask  bool
}
type jiraAllowed struct{ id, name string }
type jiraFieldMeta struct {
	id, name             string
	required, hasDefault bool
	allowed              []jiraAllowed
}
type jiraCreatePriority struct{ id, name string }
type jiraCreateExpected struct {
	project, typeID, typeName, summary string
	labels                             []string
	priority                           *jiraCreatePriority
	parent                             *string
	description                        any
}

func issueOne(key string, value any) *orderedjson.Object {
	o := orderedjson.New()
	o.Set(key, value)
	return o
}
func jiraErrorText(body any) string {
	parts := []string{}
	for _, v := range issueArrayAt(body, "errorMessages") {
		if s, ok := v.(string); ok {
			parts = append(parts, s)
		}
	}
	errs := issueValueAt(body, "errors")
	for _, key := range issueObjectKeys(errs) {
		v := issueValueAt(errs, key)
		s, ok := v.(string)
		if !ok {
			s = issueCompactValue(v)
		}
		parts = append(parts, key+": "+s)
	}
	if len(parts) > 0 {
		return strings.Join(parts, "; ")
	}
	text, ok := body.(string)
	if !ok {
		text = issueCompactValue(body)
	}
	r := []rune(text)
	if len(r) > 500 {
		r = r[:500]
	}
	return string(r)
}
func (c *JiraClient) getCreateJSON(ctx context.Context, target, what string) (int, any, error) {
	what = "jira " + what
	resp, e := c.rawGET(ctx, target, nil, what)
	if e != nil {
		return 0, nil, e
	}
	status := resp.StatusCode
	if _, limited := rateLimitWait(status, resp.Header, time.Now()); status == 401 || limited {
		return 0, nil, c.t.fail(resp, what)
	}
	defer resp.Body.Close()
	raw, e := io.ReadAll(resp.Body)
	if e != nil {
		raw = nil
	}
	text := issueLossyText(raw)
	body, e := issueJSON([]byte(text))
	if e != nil {
		body = text
	}
	return status, body, nil
}
func (c *JiraClient) createMetaPages(ctx context.Context, path, project string, keys []string) ([]any, error) {
	items := []any{}
	for i := 0; i < 10; i++ {
		target := fmt.Sprintf("%s/rest/api/3/issue/createmeta/%s?startAt=%d&maxResults=100", c.t.base, path, len(items))
		status, body, e := c.getCreateJSON(ctx, target, "createmeta")
		if e != nil {
			return nil, e
		}
		switch {
		case status >= 200 && status < 300:
		case status == 403:
			return nil, statusError("jira", "jira createmeta", status, nil, jiraErrorText(body))
		case status == 400 || status == 404:
			return nil, invalid(fmt.Sprintf("project '%s' does not exist or this Jira account cannot create issues in it (%s: %s)", project, issueStatus(status), jiraErrorText(body)))
		default:
			return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("jira createmeta failed (%s): %s", issueStatus(status), jiraErrorText(body))}
		}
		page := []any{}
		for _, key := range keys {
			if a, ok := issueValueAt(body, key).([]any); ok {
				page = a
				break
			}
		}
		got := len(page)
		items = append(items, page...)
		done := true
		if total, ok := adfUint(issueValueAt(body, "total")); ok {
			done = uint64(len(items)) >= total
		} else {
			last, ok := issueValueAt(body, "isLast").(bool)
			done = !(ok && !last)
		}
		if got == 0 || done {
			break
		}
	}
	return items, nil
}
func (c *JiraClient) createMetaTypes(ctx context.Context, project string) ([]jiraTypeMeta, error) {
	items, e := c.createMetaPages(ctx, pathSeg(project)+"/issuetypes", project, []string{"issueTypes", "values"})
	if e != nil {
		return nil, e
	}
	out := []jiraTypeMeta{}
	for _, v := range items {
		if id := issueOptionalString(v, "id"); id != nil {
			sub, _ := issueValueAt(v, "subtask").(bool)
			out = append(out, jiraTypeMeta{*id, issueStringAt(v, "name"), sub})
		}
	}
	return out, nil
}
func (c *JiraClient) createMetaFields(ctx context.Context, project, typeID string) ([]jiraFieldMeta, error) {
	items, e := c.createMetaPages(ctx, pathSeg(project)+"/issuetypes/"+pathSeg(typeID), project, []string{"fields", "values", "results"})
	if e != nil {
		return nil, e
	}
	out := []jiraFieldMeta{}
	for _, v := range items {
		id := issueOptionalString(v, "fieldId")
		if id == nil {
			id = issueOptionalString(v, "key")
		}
		if id == nil {
			continue
		}
		name := issueOptionalString(v, "name")
		if name == nil {
			name = id
		}
		required, _ := issueValueAt(v, "required").(bool)
		hasDefault, _ := issueValueAt(v, "hasDefaultValue").(bool)
		allowed := []jiraAllowed{}
		for _, a := range issueArrayAt(v, "allowedValues") {
			name := issueOptionalString(a, "name")
			if name == nil {
				name = issueOptionalString(a, "value")
			}
			n := ""
			if name != nil {
				n = *name
			}
			allowed = append(allowed, jiraAllowed{issueStringAt(a, "id"), n})
		}
		out = append(out, jiraFieldMeta{*id, *name, required, hasDefault, allowed})
	}
	return out, nil
}
func (c *JiraClient) issueTypeOf(ctx context.Context, key string) (string, int64, bool, error) {
	status, body, e := c.getCreateJSON(ctx, c.issueURL(key)+"?fields=issuetype", "parent lookup")
	if e != nil {
		return "", 0, false, e
	}
	if status >= 200 && status < 300 {
		level, _ := issueInt64(issueValueAt(body, "fields", "issuetype", "hierarchyLevel"))
		return issueStringAt(body, "fields", "issuetype", "name"), level, true, nil
	}
	if status == 403 || status == 404 {
		return "", 0, false, nil
	}
	return "", 0, false, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("jira lookup of %s failed (%s): %s", key, issueStatus(status), jiraErrorText(body))}
}
func (c *JiraClient) CreateIssueChecked(ctx context.Context, req CreateIssueReq) (CreateIssueResp, error) {
	project, wanted := strings.TrimSpace(req.ProjectKey), strings.TrimSpace(req.IssueType)
	if p := LocalProblems(req); len(p) > 0 {
		return CreateIssueResp{}, ProblemsError(project, wanted, p)
	}
	var description any
	if md, ok := nonEmpty(req.Description); ok {
		adf, e := MarkdownToADF(md)
		if e != nil {
			return CreateIssueResp{}, e
		}
		description = adf
	}
	types, e := c.createMetaTypes(ctx, project)
	if e != nil {
		return CreateIssueResp{}, e
	}
	var selected *jiraTypeMeta
	for i, t := range types {
		if t.id == wanted || asciiLower(t.name) == asciiLower(wanted) {
			selected = &types[i]
			break
		}
	}
	if selected == nil {
		names := []string{}
		for _, t := range types {
			names = append(names, t.name)
		}
		valid := strings.Join(names, ", ")
		if len(names) == 0 {
			valid = "(none — this account cannot create issues there)"
		}
		return CreateIssueResp{}, invalid(fmt.Sprintf("issue type '%s' is not valid for project '%s'; valid types: %s", wanted, project, valid))
	}
	it := *selected
	meta, e := c.createMetaFields(ctx, project, it.id)
	if e != nil {
		return CreateIssueResp{}, e
	}
	field := func(id string) *jiraFieldMeta {
		for i := range meta {
			if meta[i].id == id {
				return &meta[i]
			}
		}
		return nil
	}
	screen := fmt.Sprintf("the create screen of %s / %s", project, it.name)
	problems := []string{}
	fields := orderedjson.New()
	fields.Set("project", issueOne("key", project))
	fields.Set("issuetype", issueOne("id", it.id))
	fields.Set("summary", strings.TrimSpace(req.Summary))
	if description != nil {
		if field("description") != nil {
			fields.Set("description", description)
		} else {
			problems = append(problems, "`description` is not on "+screen+"; omit it")
		}
	}
	labels := []string{}
	for _, l := range req.Labels {
		labels = append(labels, strings.TrimSpace(l))
	}
	if len(labels) > 0 {
		if field("labels") != nil {
			fields.Set("labels", labels)
		} else {
			problems = append(problems, "`labels` is not on "+screen+"; omit it")
		}
	}
	var priority *jiraCreatePriority
	if p, ok := nonEmpty(req.Priority); ok {
		f := field("priority")
		if f == nil {
			problems = append(problems, "`priority` is not on "+screen+"; omit it")
		} else {
			for _, a := range f.allowed {
				if a.id == p || asciiLower(a.name) == asciiLower(p) {
					fields.Set("priority", issueOne("id", a.id))
					priority = &jiraCreatePriority{a.id, a.name}
					break
				}
			}
			if priority == nil {
				names := []string{}
				for _, a := range f.allowed {
					names = append(names, a.name)
				}
				problems = append(problems, fmt.Sprintf("priority '%s' is not valid; valid priorities: %s", p, strings.Join(names, ", ")))
			}
		}
	}
	parent, hasParent := nonEmpty(req.Parent)
	epic, hasEpic := nonEmpty(req.Epic)
	if hasParent && hasEpic && asciiLower(parent) != asciiLower(epic) {
		problems = append(problems, fmt.Sprintf("parent '%s' and epic '%s' disagree — in Jira Cloud the epic IS the parent; pass one of them", parent, epic))
	}
	var target *string
	if hasEpic {
		target = &epic
	} else if hasParent {
		target = &parent
	}
	if target != nil {
		if field("parent") == nil {
			problems = append(problems, "a parent / epic cannot be set on "+screen+" (no `parent` field)")
		} else {
			name, level, found, e := c.issueTypeOf(ctx, *target)
			if e != nil {
				return CreateIssueResp{}, e
			}
			if !found {
				kind := "parent"
				if hasEpic {
					kind = "epic"
				}
				problems = append(problems, fmt.Sprintf("%s '%s' does not exist or is not visible to this account", kind, *target))
			} else if hasEpic && level != 1 && asciiLower(name) != "epic" {
				problems = append(problems, fmt.Sprintf("epic '%s' is a %s, not an Epic", *target, name))
			} else {
				fields.Set("parent", issueOne("key", *target))
			}
		}
	} else if it.subtask {
		problems = append(problems, fmt.Sprintf("'%s' is a sub-task type: pass `parent` (the parent issue's key)", it.name))
	}
	reserved := []string{"project", "issuetype", "summary", "description", "labels", "priority", "parent"}
	req.Fields.Range(func(k string, v any) bool {
		if containsString(reserved, k) {
			problems = append(problems, "fields."+k+": set it with its own argument instead")
		} else if field(k) == nil {
			problems = append(problems, "fields."+k+": no such field on "+screen)
		} else {
			fields.Set(k, orderedjson.Clone(v))
		}
		return true
	})
	missing := []string{}
	for _, f := range meta {
		_, present := fields.Get(f.id)
		if f.required && !f.hasDefault && !present {
			missing = append(missing, fmt.Sprintf("%s (`%s`)", f.name, f.id))
		}
	}
	if len(missing) > 0 {
		problems = append(problems, "required fields missing: "+strings.Join(missing, ", ")+" — pass them in `fields` keyed by field id, in Jira's native value shape")
	}
	if len(problems) > 0 {
		return CreateIssueResp{}, ProblemsError(project, it.name, problems)
	}
	raw, e := orderedjson.Marshal(issueOne("fields", fields))
	if e != nil {
		return CreateIssueResp{}, core.Error{Kind: core.Upstream, Detail: "jira create_issue request: " + e.Error()}
	}
	resp, e := c.t.sendRaw(ctx, "POST", c.t.base+"/rest/api/3/issue", raw, http.Header{"Authorization": {c.t.authHeader}, "Accept": {"application/json"}, "Content-Type": {"application/json"}}, "jira create_issue")
	if e != nil {
		return CreateIssueResp{}, e
	}
	status := resp.StatusCode
	if (status < 200 || status >= 300) && status != 400 {
		return CreateIssueResp{}, c.t.fail(resp, "jira create_issue")
	}
	raw, e = io.ReadAll(resp.Body)
	resp.Body.Close()
	if e != nil {
		raw = nil
	}
	text := issueLossyText(raw)
	body, e := issueJSON([]byte(text))
	if e != nil {
		body = text
	}
	if status < 200 || status >= 300 {
		return CreateIssueResp{}, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("jira create_issue failed (%s): %s", issueStatus(status), jiraErrorText(body))}
	}
	key := issueStringAt(body, "key")
	if key == "" {
		return CreateIssueResp{}, core.Error{Kind: core.Upstream, Detail: "jira create_issue returned no key: " + issueCompactValue(body)}
	}
	exp := jiraCreateExpected{project: project, typeID: it.id, typeName: it.name, summary: strings.TrimSpace(req.Summary), labels: labels, priority: priority, parent: target, description: description}
	verification := c.verifyCreated(ctx, key, exp)
	return CreateIssueResp{Key: key, URL: c.t.base + "/browse/" + key, Verification: &verification}, nil
}
func (c *JiraClient) verifyCreated(ctx context.Context, key string, exp jiraCreateExpected) IssueVerification {
	target := c.issueURL(key) + "?fields=summary,description,issuetype,project,labels,priority,parent"
	status, body, e := c.getCreateJSON(ctx, target, "verify")
	if e != nil {
		return VerificationFromChecks([]VerificationCheck{verificationCheck("read_back", false, "the issue was created but could not be read back: "+e.Error())})
	}
	if status < 200 || status >= 300 {
		return VerificationFromChecks([]VerificationCheck{verificationCheck("read_back", false, fmt.Sprintf("the issue was created but reading it back answered %s: %s", issueStatus(status), jiraErrorText(body)))})
	}
	return VerificationFromChecks(compareCreated(key, exp, body))
}
func compareCreated(key string, exp jiraCreateExpected, body any) []VerificationCheck {
	f := issueValueAt(body, "fields")
	got := func(v any) string {
		if s, ok := v.(string); ok {
			return s
		}
		return "(none)"
	}
	gotKey := got(issueValueAt(body, "key"))
	checks := []VerificationCheck{verificationCheck("key", gotKey == key, gotKey)}
	p := got(issueValueAt(f, "project", "key"))
	checks = append(checks, verificationCheck("project", asciiLower(p) == asciiLower(exp.project), fmt.Sprintf("expected %s, got %s", exp.project, p)))
	t := got(issueValueAt(f, "issuetype", "id"))
	checks = append(checks, verificationCheck("issue_type", t == exp.typeID, fmt.Sprintf("expected %s, got %s", exp.typeName, got(issueValueAt(f, "issuetype", "name")))))
	s := got(issueValueAt(f, "summary"))
	detail := "matches"
	if s != exp.summary {
		detail = "expected " + rustdebug.Quote(exp.summary) + ", got " + rustdebug.Quote(s)
	}
	checks = append(checks, verificationCheck("summary", s == exp.summary, detail))
	if len(exp.labels) > 0 {
		want := append([]string{}, exp.labels...)
		have := []string{}
		for _, l := range issueArrayAt(f, "labels") {
			if s, ok := l.(string); ok {
				have = append(have, s)
			}
		}
		sort.Strings(want)
		sort.Strings(have)
		checks = append(checks, verificationCheck("labels", equalStrings(want, have), fmt.Sprintf("expected [%s], got [%s]", strings.Join(want, ", "), strings.Join(have, ", "))))
	}
	if exp.priority != nil {
		id := issueOptionalString(f, "priority", "id")
		checks = append(checks, verificationCheck("priority", id != nil && *id == exp.priority.id, fmt.Sprintf("expected %s, got %s", exp.priority.name, got(issueValueAt(f, "priority", "name")))))
	}
	if exp.parent != nil {
		have := got(issueValueAt(f, "parent", "key"))
		checks = append(checks, verificationCheck("parent", asciiLower(have) == asciiLower(*exp.parent), fmt.Sprintf("expected %s, got %s", *exp.parent, have)))
	}
	if exp.description != nil {
		stored := issueValueAt(f, "description")
		if !issueIsObject(stored) {
			checks = append(checks, verificationCheck("description_structure", false, "a description was sent but the issue has none"))
		} else {
			checks = append(checks, outlineCheck("description_structure", ADFOutline(exp.description), ADFOutline(stored)))
			checks = append(checks, textCheck("description_text", ADFPlainText(exp.description), ADFPlainText(stored)))
		}
	}
	return checks
}
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func issueIsObject(v any) bool {
	switch n := v.(type) {
	case *orderedjson.Object:
		return n != nil
	case map[string]any:
		return true
	case ADFDocument:
		return true
	}
	return false
}
