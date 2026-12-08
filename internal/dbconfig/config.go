// Package dbconfig ports the DB Explorer's pure profile resolution. It never
// opens a socket, tunnel, file or credential store, or grants access.
package dbconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/sshplan"
)

type Engine string

const (
	Mysql      Engine = "mysql"
	Redis      Engine = "redis"
	Mongodb    Engine = "mongodb"
	Clickhouse Engine = "clickhouse"
	Postgres   Engine = "postgres"
)

func (e Engine) DefaultPort() uint16 {
	switch e {
	case Mysql:
		return 3306
	case Redis:
		return 6379
	case Mongodb:
		return 27017
	case Clickhouse:
		return 8123
	case Postgres:
		return 5432
	}
	return 0
}

type TLSMode uint8

const (
	Disabled TLSMode = iota
	Preferred
	Required
)

func (m TLSMode) String() string {
	switch m {
	case Preferred:
		return "preferred"
	case Required:
		return "required"
	default:
		return "disabled"
	}
}
func (m TLSMode) MarshalJSON() ([]byte, error) { return json.Marshal(m.String()) }
func (m *TLSMode) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, tlsModes)
	if e != nil {
		return e
	}
	switch s {
	case "disable", "disabled":
		*m = Disabled
	case "prefer", "preferred":
		*m = Preferred
	case "require", "required":
		*m = Required
	}
	return nil
}

type TLSConfig struct {
	Mode         TLSMode `json:"mode"`
	Verify       bool    `json:"verify"`
	CACert       *string `json:"ca_cert"`
	ClientCert   *string `json:"client_cert"`
	ClientKey    *string `json:"client_key"`
	ClientKeyRef *string `json:"client_key_ref,omitempty"`
	ServerName   *string `json:"server_name"`
}

func (t *TLSConfig) UnmarshalJSON(raw []byte) error {
	v, e := parseTLS(raw)
	if e == nil {
		*t = v
	}
	return e
}

func (t TLSConfig) Enabled() bool  { return t.Mode != Disabled }
func (t TLSConfig) Required() bool { return t.Mode == Required }

type ResolvedConfig struct {
	Engine                   Engine
	Host                     string
	Port                     uint16
	User, Password, Database *string
	TLS                      TLSConfig
	Params                   map[string]json.RawMessage
}
type ParsedProfile struct {
	Config ResolvedConfig
	SSH    *sshplan.TunnelConfig
}

func (c ResolvedConfig) ParamString(key string) *string { return optString(c.Params, key) }

// String and GoString deliberately avoid Params/TLS material, which can contain
// credentials. The digest/cache lifecycle is a separate native-driver concern.
func (c ResolvedConfig) String() string {
	password := "None"
	if c.Password != nil {
		password = "<redacted>"
	}
	return fmt.Sprintf("ResolvedConfig { engine: %s, host: %q, port: %d, user: %v, password: %s, database: %v, tls_mode: %s, tls_verify: %t, params: <redacted> }", c.Engine, c.Host, c.Port, c.User, password, c.Database, c.TLS.Mode, c.TLS.Verify)
}
func (c ResolvedConfig) GoString() string { return c.String() }
func invalid(s string) error              { return core.Error{Kind: core.Invalid, Detail: s} }
func optString(p map[string]json.RawMessage, key string) *string {
	var v string
	if json.Unmarshal(p[key], &v) != nil || v == "" {
		return nil
	}
	return &v
}
func port(raw json.RawMessage) (uint16, bool, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false, nil
	}
	value := string(raw)
	if strings.HasPrefix(value, "\"") {
		if e := json.Unmarshal(raw, &value); e != nil {
			return 0, false, e
		}
		if value == "" {
			return 0, false, nil
		}
		value = strings.TrimPrefix(value, "+")
	}
	if value == "" {
		return 0, false, invalid("param 'port' must be a port number")
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return 0, false, invalid("param 'port' must be a port number")
		}
	}
	n, e := strconv.ParseUint(value, 10, 16)
	if e != nil {
		return 0, false, invalid("param 'port' must be a port number")
	}
	return uint16(n), true, nil
}

var tlsModes = []string{"disabled", "disable", "preferred", "prefer", "required", "require"}
var tlsSequenceFields = []serdejson.Field{{Name: "mode", Kind: serdejson.Enum, Variants: tlsModes, Default: true}, {Name: "verify", Kind: serdejson.Bool, Default: true}, {Name: "ca_cert", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "client_cert", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "client_key", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "server_name", Kind: serdejson.String, Nullable: true, Default: true}}
var tlsSchema = serdejson.Schema{Name: "TlsConfig", SequenceFields: tlsSequenceFields, Fields: append(append([]serdejson.Field(nil), tlsSequenceFields...), serdejson.Field{Name: "client_key_ref", Kind: serdejson.String, Nullable: true, Default: true})}
var sshSchema = serdejson.Schema{Name: "SshTunnelConfig", Fields: []serdejson.Field{{Name: "host", Kind: serdejson.String, Required: true}, {Name: "port", Kind: serdejson.Int64, Default: true, Validate: validateSSHPort}, {Name: "user", Kind: serdejson.String, Default: true}, {Name: "identity_file", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "proxy_jump", Kind: serdejson.String, Nullable: true, Default: true}}}

func validateSSHPort(raw json.RawMessage) error {
	n, e := strconv.ParseUint(string(raw), 10, 16)
	if e != nil || n > 65535 {
		return fmt.Errorf("invalid value: integer `%s`, expected u16", raw)
	}
	return nil
}
func parseTLS(raw json.RawMessage) (TLSConfig, error) {
	m, e := serdejson.Parse(raw, tlsSchema)
	if e != nil {
		return TLSConfig{}, invalid("invalid tls config: " + e.Message)
	}
	out := TLSConfig{Mode: Disabled, Verify: true}
	if r, ok := m["mode"]; ok {
		s, e := serdejson.ParseEnum(r, tlsModes)
		if e != nil {
			return out, invalid("invalid tls config: " + e.Error())
		}
		switch s {
		case "disable", "disabled":
			out.Mode = Disabled
		case "prefer", "preferred":
			out.Mode = Preferred
		case "require", "required":
			out.Mode = Required
		}
	}
	if r, ok := m["verify"]; ok {
		_ = json.Unmarshal(r, &out.Verify)
	}
	out.CACert = nullableString(m, "ca_cert")
	out.ClientCert = nullableString(m, "client_cert")
	out.ClientKey = nullableString(m, "client_key")
	out.ClientKeyRef = nullableString(m, "client_key_ref")
	out.ServerName = nullableString(m, "server_name")
	return out, nil
}
func nullableString(m map[string]json.RawMessage, key string) *string {
	raw, ok := m[key]
	if !ok || string(raw) == "null" {
		return nil
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return &s
}
func parseSSH(raw json.RawMessage) (*sshplan.TunnelConfig, error) {
	m, e := serdejson.Parse(raw, sshSchema)
	if e != nil {
		return nil, invalid("invalid ssh config: " + e.Message)
	}
	c := &sshplan.TunnelConfig{Port: 22}
	_ = json.Unmarshal(m["host"], &c.Host)
	if raw, ok := m["port"]; ok {
		_ = json.Unmarshal(raw, &c.Port)
	}
	if raw, ok := m["user"]; ok {
		_ = json.Unmarshal(raw, &c.User)
	}
	c.IdentityFile = nullableString(m, "identity_file")
	c.ProxyJump = nullableString(m, "proxy_jump")
	return c, nil
}

func Parse(conn connectionsrepo.Connection, secret *string) (ParsedProfile, error) {
	engine := Engine(conn.Kind)
	switch engine {
	case Mysql, Redis, Mongodb, Clickhouse, Postgres:
	default:
		return ParsedProfile{}, invalid(fmt.Sprintf("connection kind '%s' is not a browsable database", conn.Kind))
	}
	raw, e := serdejson.ParseValue(conn.Params)
	if e != nil {
		return ParsedProfile{}, invalid("invalid connection params: " + e.Error())
	}
	// Source config::parse receives an already materialized serde_json::Value.
	// Collapse nested duplicates before typed TLS/SSH struct extraction too.
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if e := decoder.Decode(&value); e != nil {
		return ParsedProfile{}, invalid("invalid connection params")
	}
	materialized, e := json.Marshal(value)
	if e != nil {
		return ParsedProfile{}, invalid("invalid connection params")
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(materialized, &params) != nil || params == nil {
		params = map[string]json.RawMessage{}
	}
	c := ResolvedConfig{Engine: engine, Port: engine.DefaultPort(), Password: secret, TLS: TLSConfig{Mode: Disabled, Verify: true}, Params: map[string]json.RawMessage{}}
	if host := optString(params, "host"); host != nil {
		c.Host = *host
	}
	if n, has, e := port(params["port"]); e != nil {
		return ParsedProfile{}, e
	} else if has {
		c.Port = n
	}
	c.User = optString(params, "user")
	c.Database = optString(params, "db")
	if c.Database == nil {
		c.Database = optString(params, "database")
	}
	if tls, ok := params["tls"]; ok && string(tls) != "null" {
		c.TLS, e = parseTLS(tls)
		if e != nil {
			return ParsedProfile{}, e
		}
	} else {
		var secure bool
		_ = json.Unmarshal(params["secure"], &secure)
		if secure {
			c.TLS.Mode = Required
		}
	}
	var ssh *sshplan.TunnelConfig
	if r, ok := params["ssh"]; ok && string(r) != "null" {
		ssh, e = parseSSH(r)
		if e != nil {
			return ParsedProfile{}, e
		}
	}
	for k, v := range params {
		if !strings.HasPrefix(k, "__") {
			c.Params[k] = v
		}
	}
	return ParsedProfile{Config: c, SSH: ssh}, nil
}
