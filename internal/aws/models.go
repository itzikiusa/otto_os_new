package aws

import (
	"encoding/json"
	"fmt"

	"otto/internal/awsenv"
	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/serdejson"
)

type StaticCreds = awsenv.StaticCreds
type Environment = connectionsrepo.Environment
type AuthMode string

const (
	Profile    AuthMode = "profile"
	AccessKeys AuthMode = "access_keys"
)

func (m AuthMode) MarshalJSON() ([]byte, error) {
	if m != Profile && m != AccessKeys {
		return nil, fmt.Errorf("invalid AWS auth mode")
	}
	return json.Marshal(string(m))
}

func (m *AuthMode) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, []string{"profile", "access_keys"})
	if e == nil {
		*m = AuthMode(s)
	}
	return e
}

type Identity struct {
	Account string `json:"account"`
	ARN     string `json:"arn"`
	UserID  string `json:"user_id"`
}

func (i *Identity) UnmarshalJSON(raw []byte) error {
	type plain Identity
	var value plain
	if e := decodeTypedDTO(raw, identitySchema, &value); e != nil {
		return e
	}
	*i = Identity(value)
	return nil
}

type PermState string

const (
	Allowed PermState = "allowed"
	Denied  PermState = "denied"
	Unknown PermState = "unknown"
)

func (p PermState) MarshalJSON() ([]byte, error) {
	if p == "" {
		p = Unknown
	}
	switch p {
	case Allowed, Denied, Unknown:
		return json.Marshal(string(p))
	}
	return nil, fmt.Errorf("invalid AWS permission state")
}
func (p *PermState) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, []string{"allowed", "denied", "unknown"})
	if e == nil {
		*p = PermState(s)
	}
	return e
}

type ServicePerms struct {
	S3     PermState `json:"s3"`
	SQS    PermState `json:"sqs"`
	EC2    PermState `json:"ec2"`
	Athena PermState `json:"athena"`
	EKS    PermState `json:"eks"`
	RDS    PermState `json:"rds"`
}

func (s *ServicePerms) UnmarshalJSON(raw []byte) error {
	type plain ServicePerms
	value := plain{RDS: Unknown}
	if e := decodeTypedDTO(raw, servicePermsSchema, &value); e != nil {
		return e
	}
	*s = ServicePerms(value)
	return nil
}

type Permissions struct {
	CheckedAt     chronotime.Time `json:"checked_at"`
	Identity      *Identity       `json:"identity,omitempty"`
	Services      ServicePerms    `json:"services"`
	LoginRequired bool            `json:"login_required"`
}

func (p *Permissions) UnmarshalJSON(raw []byte) error {
	type plain Permissions
	var value plain
	if e := decodeTypedDTO(raw, permissionsSchema, &value); e != nil {
		return e
	}
	*p = Permissions(value)
	return nil
}

type SessionInfo struct {
	ExpiresAt   chronotime.Time `json:"expires_at"`
	Source      string          `json:"source"`
	Refreshable bool            `json:"refreshable"`
}
type Account struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	AuthMode    AuthMode         `json:"auth_mode"`
	Profile     *string          `json:"profile"`
	Region      string           `json:"region"`
	AccessKeyID *string          `json:"access_key_id,omitempty"`
	RoleARN     *string          `json:"role_arn,omitempty"`
	EndpointURL *string          `json:"endpoint_url,omitempty"`
	Environment Environment      `json:"environment"`
	Color       *string          `json:"color,omitempty"`
	Identity    *Identity        `json:"identity,omitempty"`
	Permissions *Permissions     `json:"permissions,omitempty"`
	Session     *SessionInfo     `json:"session,omitempty"`
	CreatedBy   *string          `json:"created_by"`
	CreatedAt   chronotime.Time  `json:"created_at"`
	UpdatedAt   chronotime.Time  `json:"updated_at"`
	LastUsedAt  *chronotime.Time `json:"last_used_at"`
}

func (a *Account) UnmarshalJSON(raw []byte) error {
	type plain Account
	var value plain
	if e := decodeTypedDTO(raw, accountSchema, &value); e != nil {
		return e
	}
	*a = Account(value)
	return nil
}

func (a *Account) RedactConfiguration() {
	a.Profile = nil
	a.AccessKeyID = nil
	a.RoleARN = nil
	a.EndpointURL = nil
	a.Identity = nil
	a.Permissions = nil
	a.CreatedBy = nil
}
func AccountFromRow(r AccountRow) Account {
	mode := Profile
	if r.AuthMode == "access_keys" {
		mode = AccessKeys
	}
	a := Account{ID: r.ID, Name: r.Name, AuthMode: mode, Profile: r.Profile, Region: r.Region, Environment: r.Environment, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, LastUsedAt: r.LastUsedAt}
	var params map[string]json.RawMessage
	_ = json.Unmarshal(r.Params, &params)
	read := func(key string) *string {
		var v *string
		if json.Unmarshal(params[key], &v) == nil && v != nil && *v != "" {
			return v
		}
		return nil
	}
	a.AccessKeyID = read("access_key_id")
	a.RoleARN = read("role_arn")
	a.EndpointURL = read("endpoint_url")
	a.Color = read("color")
	if r.Identity != nil {
		if identity, e := decodeCachedIdentity(*r.Identity); e == nil {
			a.Identity = identity
		}
	}
	if r.Permissions != nil {
		if p, e := decodeCachedPermissions(*r.Permissions); e == nil {
			a.Permissions = p
		}
	}
	return a
}

type UpsertAccountRequest struct {
	Name            *string      `json:"name"`
	AuthMode        *AuthMode    `json:"auth_mode"`
	Profile         *string      `json:"profile"`
	Region          *string      `json:"region"`
	AccessKeyID     *string      `json:"access_key_id"`
	SecretAccessKey *string      `json:"secret_access_key"`
	SessionToken    *string      `json:"session_token"`
	RoleARN         *string      `json:"role_arn"`
	EndpointURL     *string      `json:"endpoint_url"`
	Environment     *Environment `json:"environment"`
	Color           *string      `json:"color"`
}
type TestResponse struct {
	OK            bool      `json:"ok"`
	LatencyMS     uint64    `json:"latency_ms"`
	Message       string    `json:"message"`
	Identity      *Identity `json:"identity,omitempty"`
	LoginRequired bool      `json:"login_required"`
}
