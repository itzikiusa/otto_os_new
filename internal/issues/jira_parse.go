package issues

import (
	"encoding/json"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"math"
	"otto/internal/orderedjson"
	"sort"
	"strconv"
	"strings"
)

func parseJiraUser(v any) JiraUser {
	var avatar *string
	urls := issueValueAt(v, "avatarUrls")
	for _, size := range []string{"48x48", "32x32", "24x24", "16x16"} {
		if raw, exists := issueObjectGet(urls, size); exists {
			if text, ok := raw.(string); ok {
				avatar = &text
			}
			break
		}
	}

	return JiraUser{AccountID: issueStringAt(v, "accountId"), DisplayName: issueStringAt(v, "displayName"), AvatarURL: avatar}
}
func issueFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, e := strconv.ParseFloat(string(n), 64)
		return f, e == nil
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return 0, false
}
func StringifyValue(v any) string {
	if v == nil {
		return ""
	}
	switch n := v.(type) {
	case string:
		return n
	case []any:
		parts := []string{}
		for _, e := range n {
			if e != nil {
				if text := StringifyValue(e); text != "" {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, ", ")
	case *orderedjson.Object:
		if n == nil {
			return ""
		}
		for _, key := range []string{"displayName", "name", "value", "key"} {
			if text := issueOptionalString(n, key); text != nil && *text != "" {
				return *text
			}
		}
		return issueCompactValue(n)
	case map[string]any:
		for _, key := range []string{"displayName", "name", "value", "key"} {
			if s, ok := n[key].(string); ok && s != "" {
				return s
			}
		}
		return issueCompactValue(n)
	case ADFDocument:
		return StringifyValue(map[string]any(n))
	case bool:
		return strconv.FormatBool(n)
	}
	if f, ok := issueFloat(v); ok {
		if math.Trunc(f) == f && math.Abs(f) < 1e15 {
			return strconv.FormatInt(int64(f), 10)
		}
		return issueCompactValue(v)
	}
	return issueCompactValue(v)
}
func issueArrayAt(v any, path ...string) []any { a, _ := issueValueAt(v, path...).([]any); return a }

func parseEditmeta(body any) []EditableField {
	skip := map[string]bool{"summary": true, "description": true, "status": true, "issuetype": true, "assignee": true, "reporter": true, "issuelinks": true, "comment": true, "attachment": true}
	m := issueValueAt(body, "fields")
	out := []EditableField{}
	for _, key := range issueObjectKeys(m) {
		if skip[key] {
			continue
		}
		meta := issueValueAt(m, key)
		name := issueOptionalString(meta, "name")
		if name == nil {
			name = &key
		}
		schemaType := issueOptionalString(meta, "schema", "type")
		if schemaType == nil {
			s := "string"
			schemaType = &s
		}
		required, _ := issueValueAt(meta, "required").(bool)
		allowed := []FieldOption{}
		for _, opt := range issueArrayAt(meta, "allowedValues") {
			id := ""
			for _, k := range []string{"id", "accountId", "key", "value", "name"} {
				if s := issueOptionalString(opt, k); s != nil {
					id = *s
					break
				}
			}
			allowed = append(allowed, FieldOption{ID: id, Label: StringifyValue(opt)})
		}
		out = append(out, EditableField{Key: key, Name: *name, SchemaType: *schemaType, Items: issueOptionalString(meta, "schema", "items"), Required: required, AllowedValues: allowed})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func ParseIssueFull(body, names any, baseURL string) IssueFull {
	key := issueStringAt(body, "key")
	fields := issueValueAt(body, "fields")
	out := IssueFull{Key: key, ID: issueStringAt(body, "id"), Summary: issueStringAt(fields, "summary"), Status: issueStringAt(fields, "status", "name"), IssueType: issueStringAt(fields, "issuetype", "name"), URL: baseURL + "/browse/" + key, Labels: []string{}, Fields: []JiraField{}, Comments: []IssueComment{}, History: []JiraChangelogEntry{}, Attachments: []JiraAttachment{}, Links: []JiraLink{}}
	if desc := issueValueAt(fields, "description"); desc != nil {
		out.DescriptionMD = ADFToMarkdown(desc)
	}
	for _, p := range []struct {
		key string
		dst **JiraUser
	}{{"assignee", &out.Assignee}, {"reporter", &out.Reporter}} {
		if v := issueValueAt(fields, p.key); v != nil {
			u := parseJiraUser(v)
			*p.dst = &u
		}
	}
	out.Priority = issueOptionalString(fields, "priority", "name")
	if out.Priority != nil && *out.Priority == "" {
		out.Priority = nil
	}
	for _, v := range issueArrayAt(fields, "labels") {
		if s, ok := v.(string); ok {
			out.Labels = append(out.Labels, s)
		}
	}
	for _, a := range issueArrayAt(fields, "attachment") {
		id := issueOptionalString(a, "id")
		if id == nil {
			continue
		}
		mime := issueOptionalString(a, "mimeType")
		if mime == nil {
			s := "application/octet-stream"
			mime = &s
		}
		size, _ := issueInt64(issueValueAt(a, "size"))
		out.Attachments = append(out.Attachments, JiraAttachment{ID: *id, Filename: issueStringAt(a, "filename"), MIME: *mime, Size: size, Created: issueStringAt(a, "created"), Author: issueStringAt(a, "author", "displayName")})
	}
	for _, l := range issueArrayAt(fields, "issuelinks") {
		for _, pair := range []struct{ field, rel string }{{"inwardIssue", "inward"}, {"outwardIssue", "outward"}} {
			if link := extractLinkedIssue(issueValueAt(l, pair.field), issueStringAt(l, "type", pair.rel)); link != nil {
				out.Links = append(out.Links, *link)
			}
		}
	}
	if link := extractLinkedIssue(issueValueAt(fields, "parent"), "Parent"); link != nil {
		out.Links = append(out.Links, *link)
	}
	if epic := issueOptionalString(fields, "customfield_10014"); epic != nil && *epic != "" {
		out.Links = append(out.Links, JiraLink{Rel: "Epic", Key: *epic, IssueType: "Epic"})
	}
	for _, sub := range issueArrayAt(fields, "subtasks") {
		if link := extractLinkedIssue(sub, "Subtask"); link != nil {
			out.Links = append(out.Links, *link)
		}
	}
	for _, c := range issueArrayAt(fields, "comment", "comments") {
		md := ""
		if v := issueValueAt(c, "body"); v != nil {
			md = ADFToMarkdown(v)
		}
		out.Comments = append(out.Comments, IssueComment{ID: issueStringAt(c, "id"), Author: issueStringAt(c, "author", "displayName"), BodyMD: md, Created: issueStringAt(c, "created")})
	}
	for _, entry := range issueArrayAt(body, "changelog", "histories") {
		items := []JiraChangeItem{}
		for _, item := range issueArrayAt(entry, "items") {
			items = append(items, JiraChangeItem{Field: issueStringAt(item, "field"), From: issueStringAt(item, "fromString"), To: issueStringAt(item, "toString")})
		}
		out.History = append(out.History, JiraChangelogEntry{Author: issueStringAt(entry, "author", "displayName"), Created: issueStringAt(entry, "created"), Items: items})
	}
	keys := issueObjectKeys(fields)
	for _, key := range keys {
		display := cases.Lower(language.Und).String(issueStringAt(names, key))
		if strings.Contains(display, "story point") {
			if n, ok := issueFloat(issueValueAt(fields, key)); ok {
				var text string
				if math.Trunc(n) == n {
					var value int64
					if n >= math.Exp2(63) {
						value = math.MaxInt64
					} else if n < math.MinInt64 {
						value = math.MinInt64
					} else {
						value = int64(n)
					}
					text = strconv.FormatInt(value, 10) + " pts"
				} else {
					text = strconv.FormatFloat(n, 'f', -1, 64) + " pts"
				}
				out.Estimate = &text
				break
			}
		}
	}
	if out.Estimate == nil {
		out.Estimate = issueOptionalString(fields, "timetracking", "originalEstimate")
		if out.Estimate != nil && *out.Estimate == "" {
			out.Estimate = nil
		}
		if out.Estimate == nil {
			secs, ok := issueInt64(issueValueAt(fields, "timeoriginalestimate"))
			if !ok || secs <= 0 {
				secs, ok = issueInt64(issueValueAt(fields, "aggregatetimeoriginalestimate"))
			}
			if ok && secs > 0 {
				days, rem := secs/28800, secs%28800
				hours, mins := rem/3600, (rem%3600)/60
				parts := []string{}
				if days > 0 {
					parts = append(parts, fmt.Sprintf("%dd", days))
				}
				if hours > 0 {
					parts = append(parts, fmt.Sprintf("%dh", hours))
				}
				if mins > 0 {
					parts = append(parts, fmt.Sprintf("%dm", mins))
				}
				text := strings.Join(parts, " ")
				if len(parts) == 0 {
					text = fmt.Sprintf("%ds", secs)
				}
				out.Estimate = &text
			}
		}
	}
	skip := map[string]bool{}
	for _, k := range []string{"summary", "description", "status", "issuetype", "assignee", "reporter", "priority", "labels", "attachment", "issuelinks", "parent", "subtasks", "comment", "customfield_10014", "worklog", "watches", "votes", "timetracking", "aggregateprogress", "progress", "creator"} {
		skip[k] = true
	}
	for _, key := range keys {
		v := issueValueAt(fields, key)
		if skip[key] || v == nil {
			continue
		}
		text := StringifyValue(v)
		if text == "" {
			continue
		}
		name := issueOptionalString(names, key)
		if name == nil {
			name = &key
		}
		out.Fields = append(out.Fields, JiraField{Key: key, Name: *name, Value: text})
	}
	sort.SliceStable(out.Fields, func(i, j int) bool { return out.Fields[i].Name < out.Fields[j].Name })
	return out
}
func extractLinkedIssue(issue any, rel string) *JiraLink {
	key := issueOptionalString(issue, "key")
	if key == nil {
		return nil
	}
	return &JiraLink{Rel: rel, Key: *key, Summary: issueStringAt(issue, "fields", "summary"), Status: issueStringAt(issue, "fields", "status", "name"), IssueType: issueStringAt(issue, "fields", "issuetype", "name")}
}
