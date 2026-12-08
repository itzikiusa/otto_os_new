// Linear response mapping follows crates/otto-issues/src/linear.rs. Value trees
// keep source numbers and object order; comments/history use source lexical time.
package issues

import (
	"math"
	"otto/internal/core"
	"sort"
	"strconv"
	"strings"
)

const GenericIssueType = "Issue"

func linearAuthValue(token string) string {
	t := strings.TrimSpace(token)
	if strings.HasPrefix(t, "lin_api_") || strings.HasPrefix(t, "Bearer ") {
		return t
	}
	return "Bearer " + t
}
func parseLinearFilter(raw string) (any, error) {
	v, e := issueJSON([]byte(strings.TrimSpace(raw)))
	if e == nil && adfIsObject(v) {
		return v, nil
	}
	return nil, core.Error{Kind: core.Invalid, Detail: `a Linear filter is a JSON IssueFilter object, e.g. {"state":{"type":{"eq":"started"}},"team":{"key":{"eq":"ENG"}}}`}
}
func linearMapError(what string, status int, v any) error {
	msg := issueOptionalString(v, "message")
	m := "unknown error"
	if msg != nil {
		m = *msg
	}
	code := issueOptionalString(v, "extensions", "code")
	if code == nil {
		code = issueOptionalString(v, "extensions", "type")
	}
	c := ""
	if code != nil {
		c = asciiLower(*code)
	}
	kind := core.Upstream
	detail := "linear " + what + ": " + m
	switch {
	case strings.Contains(asciiLower(m), "entity not found") || strings.Contains(c, "not_found"):
		kind = core.NotFound
	case status == 401 || strings.Contains(c, "authentication"):
		detail = "linear " + what + ": authentication failed — check the account's API key (" + m + ")"
	case strings.Contains(c, "invalid_input") || strings.Contains(c, "graphql_validation_failed"):
		kind = core.Invalid
	}
	return core.Error{Kind: kind, Detail: detail}
}
func linearPresent(v any, key string) (any, error) {
	if v == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "Linear issue " + key}
	}
	return v, nil
}
func linearMutationOK(what string, v any) error {
	if b, _ := issueValueAt(v, "success").(bool); b {
		return nil
	}
	return core.Error{Kind: core.Upstream, Detail: "linear " + what + ": not applied"}
}
func linearOpt(v any) *string {
	if s, ok := v.(string); ok && s != "" {
		return &s
	}
	return nil
}
func linearUserName(v any) *string {
	if v == nil {
		return nil
	}
	n := issueStringAt(v, "name")
	if n == "" {
		n = issueStringAt(v, "displayName")
	}
	return linearOpt(n)
}
func linearUser(v any) *JiraUser {
	n := linearUserName(v)
	if n == nil {
		return nil
	}
	return &JiraUser{AccountID: issueStringAt(v, "id"), DisplayName: *n, AvatarURL: issueOptionalString(v, "avatarUrl")}
}
func linearIssueType(v any) string {
	if adfIsObject(issueValueAt(v, "parent")) {
		return "Sub-issue"
	}
	return GenericIssueType
}
func linearSummary(v any) IssueSummary {
	return IssueSummary{Key: issueStringAt(v, "identifier"), Summary: issueStringAt(v, "title"), Status: issueStringAt(v, "state", "name"), IssueType: linearIssueType(v), URL: issueStringAt(v, "url"), ParentKey: linearOpt(issueValueAt(v, "parent", "identifier")), Assignee: linearUserName(issueValueAt(v, "assignee")), FixVersions: []string{}, Updated: linearOpt(issueValueAt(v, "updatedAt"))}
}
func linearPriority(v any) *string {
	if n, _ := issueFloat(issueValueAt(v, "priority")); n > 0 {
		return linearOpt(issueValueAt(v, "priorityLabel"))
	}
	return nil
}
func linearMyWork(v any) MyWorkIssue {
	var pt *string
	if adfIsObject(issueValueAt(v, "parent")) {
		s := GenericIssueType
		pt = &s
	}
	return MyWorkIssue{Key: issueStringAt(v, "identifier"), Summary: issueStringAt(v, "title"), Status: issueStringAt(v, "state", "name"), IssueType: linearIssueType(v), URL: issueStringAt(v, "url"), ProjectKey: issueStringAt(v, "team", "key"), ProjectName: issueStringAt(v, "team", "name"), ParentKey: linearOpt(issueValueAt(v, "parent", "identifier")), ParentSummary: linearOpt(issueValueAt(v, "parent", "title")), ParentType: pt, Priority: linearPriority(v), UpdatedAt: linearOpt(issueValueAt(v, "updatedAt"))}
}
func linearComment(v any) IssueComment {
	author := linearUserName(issueValueAt(v, "user"))
	if author == nil {
		author = linearOpt(issueValueAt(v, "botActor", "name"))
	}
	a := ""
	if author != nil {
		a = *author
	}
	return IssueComment{ID: issueStringAt(v, "id"), Author: a, BodyMD: issueStringAt(v, "body"), Created: issueStringAt(v, "createdAt")}
}
func linearTransitions(v any) []JiraTransition {
	current := issueStringAt(v, "state", "id")
	states := append([]any{}, issueArrayAt(v, "team", "states", "nodes")...)
	rank := func(v any) int {
		switch issueStringAt(v, "type") {
		case "triage":
			return 0
		case "backlog":
			return 1
		case "unstarted":
			return 2
		case "started":
			return 3
		case "completed":
			return 4
		case "canceled":
			return 5
		}
		return 6
	}
	sort.SliceStable(states, func(i, j int) bool {
		a, b := rank(states[i]), rank(states[j])
		if a != b {
			return a < b
		}
		af, _ := issueFloat(issueValueAt(states[i], "position"))
		bf, _ := issueFloat(issueValueAt(states[j], "position"))
		if af == 0 && bf == 0 {
			return math.Signbit(af) && !math.Signbit(bf)
		}
		return af < bf
	})
	out := []JiraTransition{}
	for _, st := range states {
		if id := issueOptionalString(st, "id"); id != nil && *id == current {
			continue
		}
		out = append(out, JiraTransition{ID: issueStringAt(st, "id"), Name: issueStringAt(st, "name"), ToStatus: issueStringAt(st, "name")})
	}
	return out
}
func linearPRs(v any) []DevPr {
	out := []DevPr{}
	for _, a := range issueArrayAt(v, "nodes") {
		u := issueStringAt(a, "url")
		if !strings.Contains(u, "/pull/") && !strings.Contains(u, "/merge_requests/") && !strings.Contains(u, "/pull-requests/") {
			continue
		}
		st := linearOpt(issueValueAt(a, "metadata", "status"))
		if st == nil {
			st = linearOpt(issueValueAt(a, "subtitle"))
		}
		status := ""
		if st != nil {
			status = *st
		}
		out = append(out, DevPr{ID: issueStringAt(a, "id"), Name: issueStringAt(a, "title"), URL: u, Status: status, Repo: issueStringAt(a, "metadata", "repoName"), LastUpdate: issueStringAt(a, "updatedAt")})
	}
	return out
}
func linearLink(rel string, v any) JiraLink {
	return JiraLink{Rel: rel, Key: issueStringAt(v, "identifier"), Summary: issueStringAt(v, "title"), Status: issueStringAt(v, "state", "name"), IssueType: GenericIssueType}
}
func linearRelationLabel(kind string, inverse bool) string {
	switch kind {
	case "blocks":
		if inverse {
			return "is blocked by"
		}
		return "blocks"
	case "duplicate":
		if inverse {
			return "is duplicated by"
		}
		return "duplicates"
	case "similar":
		return "is similar to"
	}
	return "relates to"
}
func linearInteger(n float64) int64 {
	if math.IsNaN(n) {
		return 0
	}
	if n >= math.Exp2(63) {
		return math.MaxInt64
	}
	if n < math.MinInt64 {
		return math.MinInt64
	}
	return int64(n)
}
func linearTrimNum(n float64) string {
	if math.Trunc(n) == n {
		return strconv.FormatInt(linearInteger(n), 10)
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}
func linearPriorityLabel(n float64) string {
	switch linearInteger(n) {
	case 1:
		return "Urgent"
	case 2:
		return "High"
	case 3:
		return "Medium"
	case 4:
		return "Low"
	}
	return "No priority"
}
func linearHistory(v any) *JiraChangelogEntry {
	items := []JiraChangeItem{}
	change := func(field string, from, to *string) {
		if from == nil && to == nil {
			return
		}
		a, b := "", ""
		if from != nil {
			a = *from
		}
		if to != nil {
			b = *to
		}
		items = append(items, JiraChangeItem{Field: field, From: a, To: b})
	}
	change("status", linearOpt(issueValueAt(v, "fromState", "name")), linearOpt(issueValueAt(v, "toState", "name")))
	change("assignee", linearUserName(issueValueAt(v, "fromAssignee")), linearUserName(issueValueAt(v, "toAssignee")))
	priority := func(key string) *string {
		if n, ok := issueFloat(issueValueAt(v, key)); ok {
			s := linearPriorityLabel(n)
			return &s
		}
		return nil
	}
	change("priority", priority("fromPriority"), priority("toPriority"))
	change("summary", linearOpt(issueValueAt(v, "fromTitle")), linearOpt(issueValueAt(v, "toTitle")))
	if len(items) == 0 {
		return nil
	}
	author := ""
	if a := linearUserName(issueValueAt(v, "actor")); a != nil {
		author = *a
	}
	return &JiraChangelogEntry{Author: author, Created: issueStringAt(v, "createdAt"), Items: items}
}
func ParseLinearIssueFull(v any) IssueFull {
	out := IssueFull{Key: issueStringAt(v, "identifier"), ID: issueStringAt(v, "id"), Summary: issueStringAt(v, "title"), Status: issueStringAt(v, "state", "name"), IssueType: linearIssueType(v), URL: issueStringAt(v, "url"), DescriptionMD: issueStringAt(v, "description"), Assignee: linearUser(issueValueAt(v, "assignee")), Reporter: linearUser(issueValueAt(v, "creator")), Priority: linearPriority(v), Labels: []string{}, Fields: []JiraField{}, Comments: []IssueComment{}, History: []JiraChangelogEntry{}, Attachments: []JiraAttachment{}, Links: []JiraLink{}}
	for _, l := range issueArrayAt(v, "labels", "nodes") {
		out.Labels = append(out.Labels, issueStringAt(l, "name"))
	}
	field := func(k, n string, value *string) {
		if value != nil && *value != "" {
			out.Fields = append(out.Fields, JiraField{Key: k, Name: n, Value: *value})
		}
	}
	if n := linearOpt(issueValueAt(v, "team", "name")); n != nil {
		s := *n + " (" + issueStringAt(v, "team", "key") + ")"
		field("team", "Team", &s)
	}
	field("project", "Project", linearOpt(issueValueAt(v, "project", "name")))
	if adfIsObject(issueValueAt(v, "cycle")) {
		n := linearOpt(issueValueAt(v, "cycle", "name"))
		if n == nil {
			num, _ := issueFloat(issueValueAt(v, "cycle", "number"))
			s := "Cycle " + linearTrimNum(num)
			n = &s
		}
		field("cycle", "Cycle", n)
	}
	field("projectMilestone", "Milestone", linearOpt(issueValueAt(v, "projectMilestone", "name")))
	for _, p := range [][2]string{{"dueDate", "Due date"}, {"branchName", "Git branch"}, {"createdAt", "Created"}, {"updatedAt", "Updated"}} {
		field(p[0], p[1], linearOpt(issueValueAt(v, p[0])))
	}
	lines := []string{}
	for _, a := range issueArrayAt(v, "attachments", "nodes") {
		lines = append(lines, issueStringAt(a, "title")+" — "+issueStringAt(a, "url"))
	}
	if len(lines) > 0 {
		s := strings.Join(lines, "\n")
		field("attachments", "Attachments", &s)
	}
	if adfIsObject(issueValueAt(v, "parent")) {
		out.Links = append(out.Links, linearLink("Parent", issueValueAt(v, "parent")))
	}
	for _, c := range issueArrayAt(v, "children", "nodes") {
		out.Links = append(out.Links, linearLink("Sub-issue", c))
	}
	for _, r := range issueArrayAt(v, "relations", "nodes") {
		out.Links = append(out.Links, linearLink(linearRelationLabel(issueStringAt(r, "type"), false), issueValueAt(r, "relatedIssue")))
	}
	for _, r := range issueArrayAt(v, "inverseRelations", "nodes") {
		out.Links = append(out.Links, linearLink(linearRelationLabel(issueStringAt(r, "type"), true), issueValueAt(r, "issue")))
	}
	for _, h := range issueArrayAt(v, "history", "nodes") {
		if entry := linearHistory(h); entry != nil {
			out.History = append(out.History, *entry)
		}
	}
	sort.SliceStable(out.History, func(i, j int) bool { return out.History[i].Created < out.History[j].Created })
	if n, ok := issueFloat(issueValueAt(v, "estimate")); ok {
		s := linearTrimNum(n) + " pts"
		out.Estimate = &s
	}
	return out
}
