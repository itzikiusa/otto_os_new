// Package connectionsrepo persists connection profiles and opaque Keychain
// references. It never opens remote connections or resolves secret references.
package connectionsrepo

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

type ConnectionKind string

const (
	SSH        ConnectionKind = "ssh"
	Mysql      ConnectionKind = "mysql"
	Redis      ConnectionKind = "redis"
	Mongodb    ConnectionKind = "mongodb"
	Clickhouse ConnectionKind = "clickhouse"
	Postgres   ConnectionKind = "postgres"
	Custom     ConnectionKind = "custom"
)

func ParseConnectionKind(s string) (ConnectionKind, bool) {
	switch ConnectionKind(s) {
	case SSH, Mysql, Redis, Mongodb, Clickhouse, Postgres, Custom:
		return ConnectionKind(s), true
	}
	return "", false
}
func (k ConnectionKind) String() string { return string(k) }
func (k *ConnectionKind) UnmarshalJSON(data []byte) error {
	s, e := serdejson.ParseEnum(data, []string{"ssh", "mysql", "redis", "mongodb", "clickhouse", "postgres", "custom"})
	if e != nil {
		return e
	}
	*k = ConnectionKind(s)
	return nil
}

type Environment string

const (
	Dev     Environment = "dev"
	Staging Environment = "staging"
	Prod    Environment = "prod"
)

func ParseEnvironment(s string) (Environment, bool) {
	switch Environment(s) {
	case Dev, Staging, Prod:
		return Environment(s), true
	}
	return "", false
}
func (e Environment) String() string {
	if e == "" {
		return string(Dev)
	}
	return string(e)
}
func (e Environment) IsProduction() bool           { return e == Prod }
func (e Environment) MarshalJSON() ([]byte, error) { return json.Marshal(e.String()) }
func (e *Environment) UnmarshalJSON(data []byte) error {
	s, err := serdejson.ParseEnum(data, []string{"dev", "staging", "prod"})
	if err != nil {
		return err
	}
	*e = Environment(s)
	return nil
}

type Connection struct {
	ID           string           `json:"id"`
	WorkspaceID  *string          `json:"workspace_id"`
	Name         string           `json:"name"`
	Kind         ConnectionKind   `json:"kind"`
	Params       json.RawMessage  `json:"params"`
	SecretRef    *string          `json:"secret_ref"`
	FirstCommand *string          `json:"first_command"`
	SectionID    *string          `json:"section_id"`
	Environment  Environment      `json:"environment"`
	ReadOnly     bool             `json:"read_only"`
	CreatedBy    string           `json:"created_by"`
	CreatedAt    chronotime.Time  `json:"created_at"`
	LastOpenedAt *chronotime.Time `json:"last_opened_at,omitempty"`
	Pinned       bool             `json:"pinned"`
}

func (c Connection) IsWriteGuarded() bool { return c.ReadOnly || c.Environment.IsProduction() }
func (c *Connection) UnmarshalJSON(data []byte) error {
	fields, e := serdejson.Parse(data, connectionSchema)
	if e != nil {
		return e
	}
	normalized, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	type plain Connection
	v := plain{Environment: Dev}
	if err = json.Unmarshal(normalized, &v); err != nil {
		return err
	}
	*c = Connection(v)
	return nil
}

type NewConnection struct {
	WorkspaceID  *string
	Name         string
	Kind         ConnectionKind
	Params       json.RawMessage
	SecretRef    *string
	FirstCommand *string
	SectionID    *string
	Environment  Environment
	ReadOnly     bool
	CreatedBy    string
}

// NullableString represents Rust Option<Option<&str>>: Set=false leaves the
// field untouched; Set=true with Value=nil stores SQL NULL.
type NullableString struct {
	Set   bool
	Value *string
}
type Update struct {
	Name         *string
	Params       *json.RawMessage
	SecretRef    NullableString
	FirstCommand NullableString
	SectionID    NullableString
	Environment  *Environment
	ReadOnly     *bool
}
