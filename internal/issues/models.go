// Package issues implements the source issue-account repository, tracker clients,
// and Jira/Confluence document conversions. Secrets are opaque references here.
package issues

import (
	"bytes"
	"encoding/json"
	"fmt"

	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

type IssueProviderKind string

const (
	Jira   IssueProviderKind = "jira"
	Linear IssueProviderKind = "linear"
)

func ParseProvider(s string) (IssueProviderKind, bool) {
	p := IssueProviderKind(s)
	return p, p == Jira || p == Linear
}
func (p IssueProviderKind) MarshalJSON() ([]byte, error) {
	if _, ok := ParseProvider(string(p)); !ok {
		return nil, fmt.Errorf("invalid issue provider")
	}
	return json.Marshal(string(p))
}
func (p *IssueProviderKind) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, []string{"jira", "linear"})
	if e == nil {
		*p = IssueProviderKind(s)
	}
	return e
}

type IssueAccount struct {
	ID             string            `json:"id"`
	UserID         string            `json:"user_id"`
	Provider       IssueProviderKind `json:"provider"`
	Label          string            `json:"label"`
	Email          string            `json:"email"`
	TokenRef       string            `json:"-"`
	BaseURL        string            `json:"base_url"`
	TokenExpiresAt *chronotime.Time  `json:"token_expires_at"`
	CreatedAt      chronotime.Time   `json:"created_at"`
}

func requiredString(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: true}
}
func optionalString(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true}
}
func chronoField(name string, optional bool) serdejson.Field {
	f := serdejson.Field{Name: name, Kind: serdejson.String, Required: !optional, Nullable: optional}
	f.Validate = func(raw json.RawMessage) error {
		if optional && bytes.Equal(raw, []byte("null")) {
			return nil
		}
		var t chronotime.Time
		return json.Unmarshal(raw, &t)
	}
	return f
}
func providerField() serdejson.Field {
	f := requiredString("provider")
	f.Kind = serdejson.Enum
	f.Variants = []string{"jira", "linear"}
	f.Validate = func(raw json.RawMessage) error { var p IssueProviderKind; return json.Unmarshal(raw, &p) }
	return f
}

var accountSchema = serdejson.Schema{Name: "IssueAccount", Fields: []serdejson.Field{requiredString("id"), requiredString("user_id"), providerField(), requiredString("label"), requiredString("email"), requiredString("token_ref"), requiredString("base_url"), chronoField("token_expires_at", true), chronoField("created_at", false)}}

func (a *IssueAccount) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, accountSchema)
	if e != nil {
		return e
	}
	var v IssueAccount
	for _, f := range []struct {
		name string
		dst  any
	}{{"id", &v.ID}, {"user_id", &v.UserID}, {"provider", &v.Provider}, {"label", &v.Label}, {"email", &v.Email}, {"token_ref", &v.TokenRef}, {"base_url", &v.BaseURL}, {"token_expires_at", &v.TokenExpiresAt}, {"created_at", &v.CreatedAt}} {
		if raw, ok := fields[f.name]; ok {
			if err := json.Unmarshal(raw, f.dst); err != nil {
				return err
			}
		}
	}
	*a = v
	return nil
}

type CreateIssueAccountReq struct {
	Provider       IssueProviderKind `json:"provider"`
	Label          string            `json:"label"`
	Email          string            `json:"email"`
	BaseURL        string            `json:"base_url"`
	Token          string            `json:"token"`
	TokenExpiresAt *chronotime.Time  `json:"token_expires_at"`
}

func defaultChronoField(name string) serdejson.Field {
	f := chronoField(name, true)
	f.Default = true
	return f
}

var createAccountSchema = serdejson.Schema{Name: "CreateIssueAccountReq", Fields: []serdejson.Field{providerField(), requiredString("label"), requiredString("email"), requiredString("base_url"), requiredString("token"), defaultChronoField("token_expires_at")}}

func (a *CreateIssueAccountReq) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, createAccountSchema)
	if e != nil {
		return e
	}
	var v CreateIssueAccountReq
	for _, f := range []struct {
		name string
		dst  any
	}{{"provider", &v.Provider}, {"label", &v.Label}, {"email", &v.Email}, {"base_url", &v.BaseURL}, {"token", &v.Token}, {"token_expires_at", &v.TokenExpiresAt}} {
		if b, ok := fields[f.name]; ok {
			if err := json.Unmarshal(b, f.dst); err != nil {
				return err
			}
		}
	}
	*a = v
	return nil
}

type UpdateIssueAccountReq struct {
	Label   *string `json:"label"`
	Email   *string `json:"email"`
	BaseURL *string `json:"base_url"`
	Token   *string `json:"token"`
	// Outer nil means absent/keep; pointer to inner nil means explicit null/clear.
	TokenExpiresAt **chronotime.Time `json:"token_expires_at,omitempty"`
}

var updateAccountSchema = serdejson.Schema{Name: "UpdateIssueAccountReq", Fields: []serdejson.Field{optionalString("label"), optionalString("email"), optionalString("base_url"), optionalString("token"), defaultChronoField("token_expires_at")}}

func (a *UpdateIssueAccountReq) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, updateAccountSchema)
	if e != nil {
		return e
	}
	var v UpdateIssueAccountReq
	for _, f := range []struct {
		name string
		dst  any
	}{{"label", &v.Label}, {"email", &v.Email}, {"base_url", &v.BaseURL}, {"token", &v.Token}} {
		if b, ok := fields[f.name]; ok {
			if err := json.Unmarshal(b, f.dst); err != nil {
				return err
			}
		}
	}
	if b, ok := fields["token_expires_at"]; ok {
		var inner *chronotime.Time
		if err := json.Unmarshal(b, &inner); err != nil {
			return err
		}
		v.TokenExpiresAt = &inner
	}
	*a = v
	return nil
}

func (a IssueAccount) OwnerID() string             { return a.UserID }
func CreateAccountRequestSchema() serdejson.Schema { return createAccountSchema }
func UpdateAccountRequestSchema() serdejson.Schema { return updateAccountSchema }
