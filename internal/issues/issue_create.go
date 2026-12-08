package issues

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"otto/internal/serdejson"
)

const SummaryMax = 255

type CreateIssueReq struct {
	ProjectKey  string              `json:"project_key"`
	IssueType   string              `json:"issue_type"`
	Summary     string              `json:"summary"`
	Description *string             `json:"description"`
	Labels      []string            `json:"labels"`
	Priority    *string             `json:"priority"`
	Parent      *string             `json:"parent"`
	Epic        *string             `json:"epic"`
	Fields      *orderedjson.Object `json:"fields"`
}

var createIssueSchema = func() serdejson.Schema {
	optional := func(name string) serdejson.Field { f := optionalString(name); f.Default = true; return f }
	return serdejson.Schema{Name: "CreateIssueReq", Fields: []serdejson.Field{requiredString("project_key"), requiredString("issue_type"), requiredString("summary"), optional("description"), {Name: "labels", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, optional("priority"), optional("parent"), optional("epic"), {Name: "fields", Kind: serdejson.Map, Default: true, Element: &serdejson.Field{Kind: serdejson.Value}}}}
}()

func (r *CreateIssueReq) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, createIssueSchema)
	if e != nil {
		return e
	}
	v := CreateIssueReq{Labels: []string{}, Fields: orderedjson.New()}
	for _, f := range []struct {
		name string
		dst  any
	}{{"project_key", &v.ProjectKey}, {"issue_type", &v.IssueType}, {"summary", &v.Summary}, {"description", &v.Description}, {"labels", &v.Labels}, {"priority", &v.Priority}, {"parent", &v.Parent}, {"epic", &v.Epic}} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	if raw, ok := fields["fields"]; ok {
		value, e := orderedjson.Decode(raw)
		if e != nil {
			return e
		}
		v.Fields = value.(*orderedjson.Object)
	}
	*r = v
	return nil
}
func (r CreateIssueReq) MarshalJSON() ([]byte, error) {
	type wire CreateIssueReq
	if r.Labels == nil {
		r.Labels = []string{}
	}
	if r.Fields == nil {
		r.Fields = orderedjson.New()
	}
	return json.Marshal(wire(r))
}

type VerificationCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}
type IssueVerification struct {
	OK     bool                `json:"ok"`
	Checks []VerificationCheck `json:"checks"`
}

func VerificationFromChecks(checks []VerificationCheck) IssueVerification {
	ok := len(checks) > 0
	for _, c := range checks {
		ok = ok && c.OK
	}
	if checks == nil {
		checks = []VerificationCheck{}
	}
	return IssueVerification{ok, checks}
}

type CreateIssueResp struct {
	Key          string             `json:"key"`
	URL          string             `json:"url"`
	Verification *IssueVerification `json:"verification,omitempty"`
}

func verificationCheck(name string, ok bool, detail string) VerificationCheck {
	return VerificationCheck{name, ok, detail}
}
func outlineCheck(name string, sent, stored []string) VerificationCheck {
	tables := func(o []string) string {
		var t []string
		for _, s := range o {
			if strings.HasPrefix(s, "table[") {
				t = append(t, s)
			}
		}
		if len(t) == 0 {
			return "no tables"
		}
		return strings.Join(t, ", ")
	}
	if slices.Equal(sent, stored) {
		return verificationCheck(name, true, fmt.Sprintf("%d blocks match (%s)", len(sent), tables(sent)))
	}
	n := 0
	for n < len(sent) && n < len(stored) && sent[n] == stored[n] {
		n++
	}
	at := func(o []string) string {
		if n < len(o) {
			return o[n]
		}
		return "(end)"
	}
	return verificationCheck(name, false, fmt.Sprintf("block %d differs: sent %s, stored %s (sent %d blocks with %s; stored %d blocks with %s)", n, at(sent), at(stored), len(sent), tables(sent), len(stored), tables(stored)))
}
func textCheck(name, sent, stored string) VerificationCheck {
	if sent == stored {
		return verificationCheck(name, true, fmt.Sprintf("%d characters match", utf8.RuneCountInString(sent)))
	}
	s, t := []rune(sent), []rune(stored)
	n := 0
	for n < len(s) && n < len(t) && s[n] == t[n] {
		n++
	}
	around := func(s []rune) string {
		start := max(n-10, 0)
		return string(s[min(start, len(s)):min(start+30, len(s))])
	}
	return verificationCheck(name, false, fmt.Sprintf("text differs from character %d: sent \"…%s…\", stored \"…%s…\"", n, around(s), around(t)))
}
func nonEmpty(s *string) (string, bool) {
	if s == nil {
		return "", false
	}
	v := strings.TrimSpace(*s)
	return v, v != ""
}
func LocalProblems(req CreateIssueReq) []string {
	p := []string{}
	if strings.TrimSpace(req.ProjectKey) == "" {
		p = append(p, "project_key must not be empty")
	}
	if strings.TrimSpace(req.IssueType) == "" {
		p = append(p, "issue_type must not be empty")
	}
	summary := strings.TrimSpace(req.Summary)
	if summary == "" {
		p = append(p, "summary must not be empty")
	} else if strings.ContainsAny(summary, "\n\r") {
		p = append(p, "summary must be a single line (put details in the description)")
	}
	n := utf8.RuneCountInString(summary)
	if n > SummaryMax {
		p = append(p, fmt.Sprintf("summary is %d characters; the limit is %d", n, SummaryMax))
	}
	var bad []string
	for _, l := range req.Labels {
		s := strings.TrimSpace(l)
		if s == "" || strings.ContainsFunc(s, unicode.IsSpace) {
			bad = append(bad, rustdebug.Quote(l))
		}
	}
	if len(bad) > 0 {
		p = append(p, "labels cannot be empty or contain spaces: "+strings.Join(bad, ", ")+" (use e.g. `my-label`)")
	}
	return p
}
func ProblemsError(project, issueType string, problems []string) error {
	return invalid(fmt.Sprintf("cannot create the issue in project '%s' as '%s':\n- %s", project, issueType, strings.Join(problems, "\n- ")))
}
func LinearProblems(req CreateIssueReq) []string {
	extra := []string{}
	if len(req.Labels) > 0 {
		extra = append(extra, "labels")
	}
	for _, v := range []struct {
		name string
		s    *string
	}{{"priority", req.Priority}, {"parent", req.Parent}, {"epic", req.Epic}} {
		if _, ok := nonEmpty(v.s); ok {
			extra = append(extra, v.name)
		}
	}
	if req.Fields.Len() > 0 {
		extra = append(extra, "fields")
	}
	if len(extra) == 0 {
		return []string{}
	}
	verb := "are"
	if len(extra) == 1 {
		verb = "is"
	}
	return []string{strings.Join(extra, ", ") + " " + verb + " Jira-only; a Linear account takes project_key (the team key), issue_type, summary and description"}
}

func BuildCreateIssueBody(projectKey, issueType, summary string, adf any) map[string]any {
	return map[string]any{"fields": map[string]any{"project": map[string]any{"key": projectKey}, "issuetype": map[string]any{"name": issueType}, "summary": summary, "description": adf}}
}

func CreateIssueRequestSchema() serdejson.Schema { return createIssueSchema }
