package access

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"strings"

	"otto/internal/core"
	"otto/internal/serdejson"
)

type ResourceKind string

const (
	Connection ResourceKind = "connection"
	MCPServer  ResourceKind = "mcp_server"
	AWSAccount ResourceKind = "aws_account"
	K8sCluster ResourceKind = "k8s_cluster"
)

func (k ResourceKind) String() string { return string(k) }
func ParseResourceKind(s string) (ResourceKind, bool) {
	switch ResourceKind(s) {
	case Connection, MCPServer, AWSAccount, K8sCluster:
		return ResourceKind(s), true
	}
	return "", false
}
func (k *ResourceKind) UnmarshalJSON(b []byte) error {
	v, e := serdejson.ParseEnum(b, []string{"connection", "mcp_server", "aws_account", "k8s_cluster"})
	if e != nil {
		return e
	}
	*k = ResourceKind(v)
	return nil
}

type SubjectKind string

const (
	SubjectUser  SubjectKind = "user"
	SubjectGroup SubjectKind = "group"
)

func (s *SubjectKind) UnmarshalJSON(b []byte) error {
	v, e := serdejson.ParseEnum(b, []string{"user", "group"})
	if e != nil {
		return e
	}
	*s = SubjectKind(v)
	return nil
}

type RuleEffect string

const (
	Allow RuleEffect = "allow"
	Deny  RuleEffect = "deny"
)

func (e *RuleEffect) UnmarshalJSON(b []byte) error {
	v, err := serdejson.ParseEnum(b, []string{"allow", "deny"})
	if err != nil {
		return err
	}
	*e = RuleEffect(v)
	return nil
}

type AccessMode string

const (
	Legacy   AccessMode = "legacy"
	Enforced AccessMode = "enforced"
)

func (m *AccessMode) UnmarshalJSON(b []byte) error {
	v, e := serdejson.ParseEnum(b, []string{"legacy", "enforced"})
	if e != nil {
		return e
	}
	*m = AccessMode(v)
	return nil
}

type ResourceRef struct {
	Kind  ResourceKind `json:"kind"`
	ID    string       `json:"id"`
	Child *string      `json:"child"`
}
type AccessRule struct {
	ID                     string      `json:"id"`
	SubjectKind            SubjectKind `json:"subject_kind"`
	SubjectID              string      `json:"subject_id"`
	Effect                 RuleEffect  `json:"effect"`
	Operations             []string    `json:"operations"`
	Children               *[]string   `json:"children"`
	GrantableOperations    []string    `json:"grantable_operations"`
	CredentialConnectionID *string     `json:"credential_connection_id,omitempty"`
}
type AccessPolicy struct {
	Kind       ResourceKind `json:"kind"`
	ResourceID string       `json:"resource_id"`
	Mode       AccessMode   `json:"mode"`
	Revision   int64        `json:"revision"`
	Rules      []AccessRule `json:"rules"`
}
type AccessDecision struct {
	Allowed        bool       `json:"allowed"`
	Reason         string     `json:"reason"`
	MatchedRuleIDs []string   `json:"matched_rule_ids"`
	Mode           AccessMode `json:"mode"`
}
type AccessActor struct {
	RealUserID      string  `json:"real_user_id"`
	EffectiveUserID *string `json:"effective_user_id"`
}
type AccessGroup struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description *string         `json:"description"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}
type AccessRole struct {
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	Description         *string         `json:"description"`
	Kind                ResourceKind    `json:"kind"`
	Operations          []string        `json:"operations"`
	GrantableOperations []string        `json:"grantable_operations"`
	CreatedAt           chronotime.Time `json:"created_at"`
	UpdatedAt           chronotime.Time `json:"updated_at"`
}

func LegacyPolicy(kind ResourceKind, id string) AccessPolicy {
	return AccessPolicy{Kind: kind, ResourceID: id, Mode: Legacy, Rules: []AccessRule{}}
}
func stringsOrEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
func (r AccessRule) MarshalJSON() ([]byte, error) {
	type wire AccessRule
	r.Operations = stringsOrEmpty(r.Operations)
	r.GrantableOperations = stringsOrEmpty(r.GrantableOperations)
	if r.Children != nil && *r.Children == nil {
		v := []string{}
		r.Children = &v
	}
	return json.Marshal(wire(r))
}
func (p AccessPolicy) MarshalJSON() ([]byte, error) {
	type wire AccessPolicy
	if p.Rules == nil {
		p.Rules = []AccessRule{}
	}
	return json.Marshal(wire(p))
}

var connectionOperations = []string{"discover", "db_browse", "db_query", "db_export", "db_data", "db_schema", "configure", "manage_access", "change_submit", "change_approve", "change_execute", "shell", "sftp_read", "sftp_write"}
var mcpOperations = []string{"discover", "invoke", "configure", "manage_access", "approve"}
var awsOperations = []string{"discover", "configure", "manage_access", "s3_list", "s3_read", "s3_write", "s3_delete", "s3_buckets", "ec2_view", "ec2_start", "ec2_stop", "ec2_reboot", "ec2_terminate", "sqs_view", "sqs_send", "sqs_receive", "sqs_delete", "sqs_purge", "sqs_redrive", "athena_view", "athena_query", "eks_view", "eks_import", "rds_view", "metrics"}
var k8sOperations = []string{"discover", "configure", "manage_access", "workloads_view", "resources_view", "secrets_view", "logs", "metrics", "exec", "k9s", "apply", "scale", "restart", "delete"}

func OperationsFor(k ResourceKind) []string {
	var ops []string
	switch k {
	case Connection:
		ops = connectionOperations
	case MCPServer:
		ops = mcpOperations
	case AWSAccount:
		ops = awsOperations
	case K8sCluster:
		ops = k8sOperations
	}
	return append([]string(nil), ops...)
}
func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func contains(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}
func ValidateOperation(k ResourceKind, op string) error {
	if contains(OperationsFor(k), op) {
		return nil
	}
	return invalid(fmt.Sprintf("unknown %s operation '%s'", k, op))
}
func ValidatePolicy(p AccessPolicy) error {
	if strings.TrimSpace(p.ResourceID) == "" {
		return invalid("resource id cannot be empty")
	}
	if _, ok := ParseResourceKind(string(p.Kind)); !ok {
		return invalid("invalid resource kind")
	}
	if p.Mode != Legacy && p.Mode != Enforced {
		return invalid("invalid access mode")
	}
	ids := map[string]bool{}
	for _, r := range p.Rules {
		if strings.TrimSpace(r.ID) == "" || ids[r.ID] {
			return invalid(fmt.Sprintf("duplicate or empty access rule id '%s'", r.ID))
		}
		ids[r.ID] = true
		if strings.TrimSpace(r.SubjectID) == "" {
			return invalid(fmt.Sprintf("rule '%s' has an empty subject id", r.ID))
		}
		if r.SubjectKind != SubjectUser && r.SubjectKind != SubjectGroup {
			return invalid("invalid subject kind")
		}
		if r.Effect != Allow && r.Effect != Deny {
			return invalid("invalid rule effect")
		}
		if len(r.Operations) == 0 {
			return invalid(fmt.Sprintf("rule '%s' must select at least one operation", r.ID))
		}
		for _, ops := range [][]string{r.Operations, r.GrantableOperations} {
			for _, op := range ops {
				if e := ValidateOperation(p.Kind, op); e != nil {
					return e
				}
			}
		}
		if r.CredentialConnectionID != nil && (p.Kind != Connection || r.Effect != Allow) {
			return invalid(fmt.Sprintf("rule '%s' may use credential_connection_id only for a connection allow", r.ID))
		}
		for _, op := range r.GrantableOperations {
			if !contains(r.Operations, op) {
				return invalid(fmt.Sprintf("rule '%s' grants delegation beyond its allowed operations", r.ID))
			}
		}
		if r.Effect == Deny && len(r.GrantableOperations) > 0 {
			return invalid(fmt.Sprintf("deny rule '%s' cannot delegate operations", r.ID))
		}
		if r.Children != nil {
			if len(*r.Children) == 0 {
				return invalid(fmt.Sprintf("rule '%s' must select at least one non-empty child", r.ID))
			}
			seen := map[string]bool{}
			for _, child := range *r.Children {
				if strings.TrimSpace(child) == "" {
					return invalid(fmt.Sprintf("rule '%s' must select at least one non-empty child", r.ID))
				}
				if seen[child] {
					return invalid(fmt.Sprintf("rule '%s' contains duplicate children", r.ID))
				}
				seen[child] = true
			}
		}
	}
	return nil
}

func (r AccessRole) MarshalJSON() ([]byte, error) {
	type wire AccessRole
	r.Operations = stringsOrEmpty(r.Operations)
	r.GrantableOperations = stringsOrEmpty(r.GrantableOperations)
	return json.Marshal(wire(r))
}
func (d AccessDecision) MarshalJSON() ([]byte, error) {
	type wire AccessDecision
	d.MatchedRuleIDs = stringsOrEmpty(d.MatchedRuleIDs)
	return json.Marshal(wire(d))
}
