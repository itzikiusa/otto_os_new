// Source domain and Jira DTOs. Field order and Serde positional/optional rules
// mirror the source declarations; network parsers live separately.
package issues

import (
	"encoding/json"
	"otto/internal/serdejson"
)

// IssueProject mirrors crates/otto-core/src/domain.rs:795.
type IssueProject struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

func schemaIssueProject() *serdejson.Schema {
	return &serdejson.Schema{Name: "IssueProject", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "name", Kind: serdejson.String, Required: true},
	}}
}
func (v *IssueProject) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaIssueProject())
	if e != nil {
		return e
	}
	var next IssueProject
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"key", &next.Key},
		{"name", &next.Name},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// IssueSummary mirrors crates/otto-core/src/domain.rs:806.
type IssueSummary struct {
	Key         string   `json:"key"`
	Summary     string   `json:"summary"`
	Status      string   `json:"status"`
	IssueType   string   `json:"issue_type"`
	URL         string   `json:"url"`
	ParentKey   *string  `json:"parent_key,omitempty"`
	Assignee    *string  `json:"assignee,omitempty"`
	FixVersions []string `json:"fix_versions,omitempty"`
	Updated     *string  `json:"updated,omitempty"`
}

func schemaIssueSummary() *serdejson.Schema {
	return &serdejson.Schema{Name: "IssueSummary", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "summary", Kind: serdejson.String, Required: true},
		{Name: "status", Kind: serdejson.String, Required: true},
		{Name: "issue_type", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "parent_key", Kind: serdejson.String, Nullable: true, Default: true},
		{Name: "assignee", Kind: serdejson.String, Nullable: true, Default: true},
		{Name: "fix_versions", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.String, Required: true}, Default: true},
		{Name: "updated", Kind: serdejson.String, Nullable: true, Default: true},
	}}
}
func (v *IssueSummary) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaIssueSummary())
	if e != nil {
		return e
	}
	var next IssueSummary
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"key", &next.Key},
		{"summary", &next.Summary},
		{"status", &next.Status},
		{"issue_type", &next.IssueType},
		{"url", &next.URL},
		{"parent_key", &next.ParentKey},
		{"assignee", &next.Assignee},
		{"fix_versions", &next.FixVersions},
		{"updated", &next.Updated},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// MyWorkIssue mirrors crates/otto-core/src/domain.rs:826.
type MyWorkIssue struct {
	Key           string  `json:"key"`
	Summary       string  `json:"summary"`
	Status        string  `json:"status"`
	IssueType     string  `json:"issue_type"`
	URL           string  `json:"url"`
	ProjectKey    string  `json:"project_key"`
	ProjectName   string  `json:"project_name"`
	ParentKey     *string `json:"parent_key"`
	ParentSummary *string `json:"parent_summary"`
	ParentType    *string `json:"parent_type"`
	Priority      *string `json:"priority"`
	UpdatedAt     *string `json:"updated_at"`
}

func schemaMyWorkIssue() *serdejson.Schema {
	return &serdejson.Schema{Name: "MyWorkIssue", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "summary", Kind: serdejson.String, Required: true},
		{Name: "status", Kind: serdejson.String, Required: true},
		{Name: "issue_type", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "project_key", Kind: serdejson.String, Required: true},
		{Name: "project_name", Kind: serdejson.String, Required: true},
		{Name: "parent_key", Kind: serdejson.String, Nullable: true},
		{Name: "parent_summary", Kind: serdejson.String, Nullable: true},
		{Name: "parent_type", Kind: serdejson.String, Nullable: true},
		{Name: "priority", Kind: serdejson.String, Nullable: true},
		{Name: "updated_at", Kind: serdejson.String, Nullable: true},
	}}
}
func (v *MyWorkIssue) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaMyWorkIssue())
	if e != nil {
		return e
	}
	var next MyWorkIssue
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"key", &next.Key},
		{"summary", &next.Summary},
		{"status", &next.Status},
		{"issue_type", &next.IssueType},
		{"url", &next.URL},
		{"project_key", &next.ProjectKey},
		{"project_name", &next.ProjectName},
		{"parent_key", &next.ParentKey},
		{"parent_summary", &next.ParentSummary},
		{"parent_type", &next.ParentType},
		{"priority", &next.Priority},
		{"updated_at", &next.UpdatedAt},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// IssueDetail mirrors crates/otto-core/src/domain.rs:845.
type IssueDetail struct {
	Key         string `json:"key"`
	Summary     string `json:"summary"`
	Status      string `json:"status"`
	IssueType   string `json:"issue_type"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Assignee    string `json:"assignee"`
}

func schemaIssueDetail() *serdejson.Schema {
	return &serdejson.Schema{Name: "IssueDetail", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "summary", Kind: serdejson.String, Required: true},
		{Name: "status", Kind: serdejson.String, Required: true},
		{Name: "issue_type", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "description", Kind: serdejson.String, Required: true},
		{Name: "assignee", Kind: serdejson.String, Required: true},
	}}
}
func (v *IssueDetail) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaIssueDetail())
	if e != nil {
		return e
	}
	var next IssueDetail
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"key", &next.Key},
		{"summary", &next.Summary},
		{"status", &next.Status},
		{"issue_type", &next.IssueType},
		{"url", &next.URL},
		{"description", &next.Description},
		{"assignee", &next.Assignee},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// IssueComment mirrors crates/otto-issues/src/jira.rs:121.
type IssueComment struct {
	ID      string `json:"id"`
	Author  string `json:"author"`
	BodyMD  string `json:"body_md"`
	Created string `json:"created"`
}

func schemaIssueComment() *serdejson.Schema {
	return &serdejson.Schema{Name: "IssueComment", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "author", Kind: serdejson.String, Required: true},
		{Name: "body_md", Kind: serdejson.String, Required: true},
		{Name: "created", Kind: serdejson.String, Required: true},
	}}
}
func (v *IssueComment) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaIssueComment())
	if e != nil {
		return e
	}
	var next IssueComment
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"id", &next.ID},
		{"author", &next.Author},
		{"body_md", &next.BodyMD},
		{"created", &next.Created},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// JiraUser mirrors crates/otto-issues/src/jira.rs:130.
type JiraUser struct {
	AccountID   string  `json:"account_id"`
	DisplayName string  `json:"display_name"`
	AvatarURL   *string `json:"avatar_url"`
}

func schemaJiraUser() *serdejson.Schema {
	return &serdejson.Schema{Name: "JiraUser", Fields: []serdejson.Field{
		{Name: "account_id", Kind: serdejson.String, Required: true},
		{Name: "display_name", Kind: serdejson.String, Required: true},
		{Name: "avatar_url", Kind: serdejson.String, Nullable: true},
	}}
}
func (v *JiraUser) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaJiraUser())
	if e != nil {
		return e
	}
	var next JiraUser
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"account_id", &next.AccountID},
		{"display_name", &next.DisplayName},
		{"avatar_url", &next.AvatarURL},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// JiraField mirrors crates/otto-issues/src/jira.rs:138.
type JiraField struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

func schemaJiraField() *serdejson.Schema {
	return &serdejson.Schema{Name: "JiraField", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "name", Kind: serdejson.String, Required: true},
		{Name: "value", Kind: serdejson.String, Required: true},
	}}
}
func (v *JiraField) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaJiraField())
	if e != nil {
		return e
	}
	var next JiraField
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"key", &next.Key},
		{"name", &next.Name},
		{"value", &next.Value},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// FieldOption mirrors crates/otto-issues/src/jira.rs:149.
type FieldOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func schemaFieldOption() *serdejson.Schema {
	return &serdejson.Schema{Name: "FieldOption", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "label", Kind: serdejson.String, Required: true},
	}}
}
func (v *FieldOption) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaFieldOption())
	if e != nil {
		return e
	}
	var next FieldOption
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"id", &next.ID},
		{"label", &next.Label},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// EditableField mirrors crates/otto-issues/src/jira.rs:159.
type EditableField struct {
	Key           string        `json:"key"`
	Name          string        `json:"name"`
	SchemaType    string        `json:"schema_type"`
	Items         *string       `json:"items"`
	AllowedValues []FieldOption `json:"allowed_values"`
	Required      bool          `json:"required"`
}

func schemaEditableField() *serdejson.Schema {
	return &serdejson.Schema{Name: "EditableField", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "name", Kind: serdejson.String, Required: true},
		{Name: "schema_type", Kind: serdejson.String, Required: true},
		{Name: "items", Kind: serdejson.String, Nullable: true},
		{Name: "allowed_values", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaFieldOption(), Required: true}, Required: true},
		{Name: "required", Kind: serdejson.Bool, Required: true},
	}}
}
func (v *EditableField) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaEditableField())
	if e != nil {
		return e
	}
	var next EditableField
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"key", &next.Key},
		{"name", &next.Name},
		{"schema_type", &next.SchemaType},
		{"items", &next.Items},
		{"allowed_values", &next.AllowedValues},
		{"required", &next.Required},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}
func (v EditableField) MarshalJSON() ([]byte, error) {
	type wire EditableField
	if v.AllowedValues == nil {
		v.AllowedValues = []FieldOption{}
	}
	return json.Marshal(wire(v))
}

// JiraAttachment mirrors crates/otto-issues/src/jira.rs:177.
type JiraAttachment struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	MIME     string `json:"mime"`
	Size     int64  `json:"size"`
	Created  string `json:"created"`
	Author   string `json:"author"`
}

func schemaJiraAttachment() *serdejson.Schema {
	return &serdejson.Schema{Name: "JiraAttachment", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "filename", Kind: serdejson.String, Required: true},
		{Name: "mime", Kind: serdejson.String, Required: true},
		{Name: "size", Kind: serdejson.Int64, Required: true},
		{Name: "created", Kind: serdejson.String, Required: true},
		{Name: "author", Kind: serdejson.String, Required: true},
	}}
}
func (v *JiraAttachment) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaJiraAttachment())
	if e != nil {
		return e
	}
	var next JiraAttachment
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"id", &next.ID},
		{"filename", &next.Filename},
		{"mime", &next.MIME},
		{"size", &next.Size},
		{"created", &next.Created},
		{"author", &next.Author},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// JiraLink mirrors crates/otto-issues/src/jira.rs:188.
type JiraLink struct {
	Rel       string `json:"rel"`
	Key       string `json:"key"`
	Summary   string `json:"summary"`
	Status    string `json:"status"`
	IssueType string `json:"issue_type"`
}

func schemaJiraLink() *serdejson.Schema {
	return &serdejson.Schema{Name: "JiraLink", Fields: []serdejson.Field{
		{Name: "rel", Kind: serdejson.String, Required: true},
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "summary", Kind: serdejson.String, Required: true},
		{Name: "status", Kind: serdejson.String, Required: true},
		{Name: "issue_type", Kind: serdejson.String, Required: true},
	}}
}
func (v *JiraLink) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaJiraLink())
	if e != nil {
		return e
	}
	var next JiraLink
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"rel", &next.Rel},
		{"key", &next.Key},
		{"summary", &next.Summary},
		{"status", &next.Status},
		{"issue_type", &next.IssueType},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// JiraTransition mirrors crates/otto-issues/src/jira.rs:200.
type JiraTransition struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ToStatus string `json:"to_status"`
}

func schemaJiraTransition() *serdejson.Schema {
	return &serdejson.Schema{Name: "JiraTransition", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "name", Kind: serdejson.String, Required: true},
		{Name: "to_status", Kind: serdejson.String, Required: true},
	}}
}
func (v *JiraTransition) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaJiraTransition())
	if e != nil {
		return e
	}
	var next JiraTransition
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"id", &next.ID},
		{"name", &next.Name},
		{"to_status", &next.ToStatus},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// JiraChangelogEntry mirrors crates/otto-issues/src/jira.rs:208.
type JiraChangelogEntry struct {
	Author  string           `json:"author"`
	Created string           `json:"created"`
	Items   []JiraChangeItem `json:"items"`
}

func schemaJiraChangelogEntry() *serdejson.Schema {
	return &serdejson.Schema{Name: "JiraChangelogEntry", Fields: []serdejson.Field{
		{Name: "author", Kind: serdejson.String, Required: true},
		{Name: "created", Kind: serdejson.String, Required: true},
		{Name: "items", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaJiraChangeItem(), Required: true}, Required: true},
	}}
}
func (v *JiraChangelogEntry) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaJiraChangelogEntry())
	if e != nil {
		return e
	}
	var next JiraChangelogEntry
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"author", &next.Author},
		{"created", &next.Created},
		{"items", &next.Items},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}
func (v JiraChangelogEntry) MarshalJSON() ([]byte, error) {
	type wire JiraChangelogEntry
	if v.Items == nil {
		v.Items = []JiraChangeItem{}
	}
	return json.Marshal(wire(v))
}

// JiraChangeItem mirrors crates/otto-issues/src/jira.rs:216.
type JiraChangeItem struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

func schemaJiraChangeItem() *serdejson.Schema {
	return &serdejson.Schema{Name: "JiraChangeItem", Fields: []serdejson.Field{
		{Name: "field", Kind: serdejson.String, Required: true},
		{Name: "from", Kind: serdejson.String, Required: true},
		{Name: "to", Kind: serdejson.String, Required: true},
	}}
}
func (v *JiraChangeItem) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaJiraChangeItem())
	if e != nil {
		return e
	}
	var next JiraChangeItem
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"field", &next.Field},
		{"from", &next.From},
		{"to", &next.To},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// IssueFull mirrors crates/otto-issues/src/jira.rs:224.
type IssueFull struct {
	Key           string               `json:"key"`
	ID            string               `json:"id"`
	Summary       string               `json:"summary"`
	Status        string               `json:"status"`
	IssueType     string               `json:"issue_type"`
	URL           string               `json:"url"`
	DescriptionMD string               `json:"description_md"`
	Assignee      *JiraUser            `json:"assignee"`
	Reporter      *JiraUser            `json:"reporter"`
	Priority      *string              `json:"priority"`
	Labels        []string             `json:"labels"`
	Fields        []JiraField          `json:"fields"`
	Comments      []IssueComment       `json:"comments"`
	History       []JiraChangelogEntry `json:"history"`
	Attachments   []JiraAttachment     `json:"attachments"`
	Links         []JiraLink           `json:"links"`
	Estimate      *string              `json:"estimate"`
}

func schemaIssueFull() *serdejson.Schema {
	return &serdejson.Schema{Name: "IssueFull", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "summary", Kind: serdejson.String, Required: true},
		{Name: "status", Kind: serdejson.String, Required: true},
		{Name: "issue_type", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "description_md", Kind: serdejson.String, Required: true},
		{Name: "assignee", Kind: serdejson.Struct, Schema: schemaJiraUser(), Nullable: true},
		{Name: "reporter", Kind: serdejson.Struct, Schema: schemaJiraUser(), Nullable: true},
		{Name: "priority", Kind: serdejson.String, Nullable: true},
		{Name: "labels", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.String, Required: true}, Required: true},
		{Name: "fields", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaJiraField(), Required: true}, Required: true},
		{Name: "comments", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaIssueComment(), Required: true}, Required: true},
		{Name: "history", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaJiraChangelogEntry(), Required: true}, Required: true},
		{Name: "attachments", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaJiraAttachment(), Required: true}, Required: true},
		{Name: "links", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaJiraLink(), Required: true}, Required: true},
		{Name: "estimate", Kind: serdejson.String, Nullable: true},
	}}
}
func (v *IssueFull) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaIssueFull())
	if e != nil {
		return e
	}
	var next IssueFull
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"key", &next.Key},
		{"id", &next.ID},
		{"summary", &next.Summary},
		{"status", &next.Status},
		{"issue_type", &next.IssueType},
		{"url", &next.URL},
		{"description_md", &next.DescriptionMD},
		{"assignee", &next.Assignee},
		{"reporter", &next.Reporter},
		{"priority", &next.Priority},
		{"labels", &next.Labels},
		{"fields", &next.Fields},
		{"comments", &next.Comments},
		{"history", &next.History},
		{"attachments", &next.Attachments},
		{"links", &next.Links},
		{"estimate", &next.Estimate},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}
func (v IssueFull) MarshalJSON() ([]byte, error) {
	type wire IssueFull
	if v.Labels == nil {
		v.Labels = []string{}
	}
	if v.Fields == nil {
		v.Fields = []JiraField{}
	}
	if v.Comments == nil {
		v.Comments = []IssueComment{}
	}
	if v.History == nil {
		v.History = []JiraChangelogEntry{}
	}
	if v.Attachments == nil {
		v.Attachments = []JiraAttachment{}
	}
	if v.Links == nil {
		v.Links = []JiraLink{}
	}
	return json.Marshal(wire(v))
}

// DevBranch mirrors crates/otto-issues/src/jira.rs:250.
type DevBranch struct {
	Name       string  `json:"name"`
	URL        string  `json:"url"`
	Repo       string  `json:"repo"`
	LastCommit *string `json:"last_commit"`
}

func schemaDevBranch() *serdejson.Schema {
	return &serdejson.Schema{Name: "DevBranch", Fields: []serdejson.Field{
		{Name: "name", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "repo", Kind: serdejson.String, Required: true},
		{Name: "last_commit", Kind: serdejson.String, Nullable: true},
	}}
}
func (v *DevBranch) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaDevBranch())
	if e != nil {
		return e
	}
	var next DevBranch
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"name", &next.Name},
		{"url", &next.URL},
		{"repo", &next.Repo},
		{"last_commit", &next.LastCommit},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// DevCommit mirrors crates/otto-issues/src/jira.rs:259.
type DevCommit struct {
	ID        string `json:"id"`
	Message   string `json:"message"`
	URL       string `json:"url"`
	Author    string `json:"author"`
	Timestamp string `json:"timestamp"`
	Repo      string `json:"repo"`
}

func schemaDevCommit() *serdejson.Schema {
	return &serdejson.Schema{Name: "DevCommit", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "message", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "author", Kind: serdejson.String, Required: true},
		{Name: "timestamp", Kind: serdejson.String, Required: true},
		{Name: "repo", Kind: serdejson.String, Required: true},
	}}
}
func (v *DevCommit) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaDevCommit())
	if e != nil {
		return e
	}
	var next DevCommit
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"id", &next.ID},
		{"message", &next.Message},
		{"url", &next.URL},
		{"author", &next.Author},
		{"timestamp", &next.Timestamp},
		{"repo", &next.Repo},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// DevPr mirrors crates/otto-issues/src/jira.rs:271.
type DevPr struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Status     string `json:"status"`
	Repo       string `json:"repo"`
	LastUpdate string `json:"last_update"`
}

func schemaDevPr() *serdejson.Schema {
	return &serdejson.Schema{Name: "DevPr", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "name", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "status", Kind: serdejson.String, Required: true},
		{Name: "repo", Kind: serdejson.String, Required: true},
		{Name: "last_update", Kind: serdejson.String, Required: true},
	}}
}
func (v *DevPr) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaDevPr())
	if e != nil {
		return e
	}
	var next DevPr
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"id", &next.ID},
		{"name", &next.Name},
		{"url", &next.URL},
		{"status", &next.Status},
		{"repo", &next.Repo},
		{"last_update", &next.LastUpdate},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}

// DevStatus mirrors crates/otto-issues/src/jira.rs:283.
type DevStatus struct {
	Branches     []DevBranch `json:"branches"`
	Commits      []DevCommit `json:"commits"`
	PullRequests []DevPr     `json:"pull_requests"`
}

func schemaDevStatus() *serdejson.Schema {
	return &serdejson.Schema{Name: "DevStatus", Fields: []serdejson.Field{
		{Name: "branches", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaDevBranch(), Required: true}, Required: true},
		{Name: "commits", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaDevCommit(), Required: true}, Required: true},
		{Name: "pull_requests", Kind: serdejson.Array, Element: &serdejson.Field{Name: "", Kind: serdejson.Struct, Schema: schemaDevPr(), Required: true}, Required: true},
	}}
}
func (v *DevStatus) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaDevStatus())
	if e != nil {
		return e
	}
	var next DevStatus
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"branches", &next.Branches},
		{"commits", &next.Commits},
		{"pull_requests", &next.PullRequests},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}
func (v DevStatus) MarshalJSON() ([]byte, error) {
	type wire DevStatus
	if v.Branches == nil {
		v.Branches = []DevBranch{}
	}
	if v.Commits == nil {
		v.Commits = []DevCommit{}
	}
	if v.PullRequests == nil {
		v.PullRequests = []DevPr{}
	}
	return json.Marshal(wire(v))
}

// CreatedIssue mirrors crates/otto-issues/src/jira.rs:291.
type CreatedIssue struct {
	Key string `json:"key"`
	URL string `json:"url"`
}

func schemaCreatedIssue() *serdejson.Schema {
	return &serdejson.Schema{Name: "CreatedIssue", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
	}}
}
func (v *CreatedIssue) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, *schemaCreatedIssue())
	if e != nil {
		return e
	}
	var next CreatedIssue
	for _, f := range []struct {
		name string
		dst  any
	}{
		{"key", &next.Key},
		{"url", &next.URL},
	} {
		if b, ok := fields[f.name]; ok {
			if e := json.Unmarshal(b, f.dst); e != nil {
				return e
			}
		}
	}
	*v = next
	return nil
}
