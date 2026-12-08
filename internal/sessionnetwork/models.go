// Package sessionnetwork owns source session-scoped SSH forwarding profiles.
// Profiles and status contain no credentials; shell access is rechecked at launch.
package sessionnetwork

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
)

type Endpoint struct {
	Name       string  `json:"name"`
	RemoteHost string  `json:"remote_host"`
	RemotePort uint16  `json:"remote_port"`
	HostEnv    *string `json:"host_env"`
	PortEnv    *string `json:"port_env"`
}
type ProfileInput struct {
	Name            string     `json:"name"`
	SSHConnectionID string     `json:"ssh_connection_id"`
	Endpoints       []Endpoint `json:"endpoints"`
	Archived        bool       `json:"archived"`
}
type Profile struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	ProfileInput
	Version   int64           `json:"version"`
	CreatedBy string          `json:"created_by"`
	CreatedAt chronotime.Time `json:"created_at"`
	UpdatedAt chronotime.Time `json:"updated_at"`
}
type LocalEndpoint struct {
	Name       string  `json:"name"`
	Host       string  `json:"host"`
	Port       uint16  `json:"port"`
	RemoteHost string  `json:"remote_host"`
	RemotePort uint16  `json:"remote_port"`
	HostEnv    *string `json:"host_env"`
	PortEnv    *string `json:"port_env"`
}
type Status struct {
	ProfileID      *string         `json:"profile_id"`
	ProfileName    *string         `json:"profile_name"`
	ProfileVersion *int64          `json:"profile_version"`
	Status         string          `json:"status"`
	Error          *string         `json:"error"`
	Endpoints      []LocalEndpoint `json:"endpoints"`
}

func DefaultStatus() Status          { return Status{Status: "disabled", Endpoints: []LocalEndpoint{}} }
func invalid(detail string) error    { return core.Error{Kind: core.Invalid, Detail: detail} }
func port(raw json.RawMessage) error { _, e := strconv.ParseUint(string(raw), 10, 16); return e }

var endpointSchema = serdejson.Schema{Name: "NetworkEndpoint", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true}, {Name: "remote_host", Kind: serdejson.String, Required: true}, {Name: "remote_port", Kind: serdejson.Int64, Required: true, Validate: port}, {Name: "host_env", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "port_env", Kind: serdejson.String, Nullable: true, Default: true},
}}
var inputSchema = serdejson.Schema{Name: "NetworkProfileInput", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true}, {Name: "ssh_connection_id", Kind: serdejson.String, Required: true}, {Name: "endpoints", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &endpointSchema}}, {Name: "archived", Kind: serdejson.Bool, Default: true},
}}

func normalized(data []byte, schema serdejson.Schema) ([]byte, error) {
	fields, e := serdejson.Parse(data, schema)
	if e != nil {
		return nil, e
	}
	return json.Marshal(fields)
}
func (p *Endpoint) UnmarshalJSON(data []byte) error {
	data, e := normalized(data, endpointSchema)
	if e != nil {
		return e
	}
	type plain Endpoint
	var v plain
	e = json.Unmarshal(data, &v)
	if e == nil {
		*p = Endpoint(v)
	}
	return e
}
func (p *ProfileInput) UnmarshalJSON(data []byte) error {
	data, e := normalized(data, inputSchema)
	if e != nil {
		return e
	}
	type plain ProfileInput
	var v plain
	e = json.Unmarshal(data, &v)
	if e == nil {
		*p = ProfileInput(v)
	}
	return e
}

// Flattened source Profile cannot use the embedded Input's decoder, which
// would otherwise swallow identity and revision fields in encoding/json.
func (p *Profile) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(data, &fields); e != nil {
		return e
	}
	var input ProfileInput
	if e := json.Unmarshal(data, &input); e != nil {
		return e
	}
	timeField := func(raw json.RawMessage) error { var t chronotime.Time; return json.Unmarshal(raw, &t) }
	schema := serdejson.Schema{Name: "NetworkProfile", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "workspace_id", Kind: serdejson.String, Required: true}, {Name: "version", Kind: serdejson.Int64, Required: true}, {Name: "created_by", Kind: serdejson.String, Required: true}, {Name: "created_at", Kind: serdejson.String, Required: true, Validate: timeField}, {Name: "updated_at", Kind: serdejson.String, Required: true, Validate: timeField}}}
	identity, e := normalized(data, schema)
	if e != nil {
		return e
	}
	var out struct {
		ID          string          `json:"id"`
		WorkspaceID string          `json:"workspace_id"`
		Version     int64           `json:"version"`
		CreatedBy   string          `json:"created_by"`
		CreatedAt   chronotime.Time `json:"created_at"`
		UpdatedAt   chronotime.Time `json:"updated_at"`
	}
	if e = json.Unmarshal(identity, &out); e != nil {
		return e
	}
	*p = Profile{out.ID, out.WorkspaceID, input, out.Version, out.CreatedBy, out.CreatedAt, out.UpdatedAt}
	return nil
}
func ValidHost(host string) bool {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		ip, e := netip.ParseAddr(host[1 : len(host)-1])
		return e == nil && ip.Is6() && ip.Zone() == ""
	}
	if host == "" || len(host) > 253 || host[0] == '-' {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if !(asciiAlpha(c) || asciiDigit(c) || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func asciiAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func asciiDigit(c byte) bool { return c >= '0' && c <= '9' }
func identifier(name string) bool {
	if name == "" || len(name) > 32 || !asciiAlpha(name[0]) {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !asciiAlpha(name[i]) && !asciiDigit(name[i]) && name[i] != '_' {
			return false
		}
	}
	return true
}
func mapping(name string, host bool) bool {
	suffix, pg := "_PORT", "PGPORT"
	if host {
		suffix, pg = "_HOST", "PGHOST"
	}
	if len(name) == 0 || len(name) > 64 || !(strings.HasSuffix(name, suffix) || name == pg) || strings.HasPrefix(name, "OTTO_") || strings.HasPrefix(name, "LD_") || strings.HasPrefix(name, "DYLD_") || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !(name[i] >= 'A' && name[i] <= 'Z' || asciiDigit(name[i]) || name[i] == '_') {
			return false
		}
	}
	return true
}
func (p ProfileInput) Validate() error {
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 200 {
		return invalid("network profile name must be 1–200 bytes")
	}
	if strings.TrimSpace(p.SSHConnectionID) == "" {
		return invalid("select an SSH connection")
	}
	if len(p.Endpoints) == 0 || len(p.Endpoints) > 8 {
		return invalid("a network profile needs 1–8 endpoints")
	}
	names, envs := map[string]bool{}, map[string]bool{}
	for _, e := range p.Endpoints {
		name := strings.ToUpper(e.Name)
		if !identifier(e.Name) || names[name] {
			return invalid("endpoint names must be unique identifiers of 1–32 characters")
		}
		names[name] = true
		if !ValidHost(e.RemoteHost) || e.RemotePort == 0 {
			return invalid("endpoint needs a valid DNS/IP host and nonzero port")
		}
		for _, m := range []struct {
			name *string
			host bool
		}{{e.HostEnv, true}, {e.PortEnv, false}} {
			if m.name != nil {
				key := *m.name
				if !mapping(key, m.host) || envs[key] {
					return invalid("environment mappings must be unique *_HOST/*_PORT names (or PGHOST/PGPORT), outside reserved prefixes")
				}
				envs[key] = true
			}
		}
	}
	return nil
}
func valueObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	value, e := serdejson.ParseValue(raw)
	if e != nil {
		return nil, e
	}
	if len(value) == 0 || value[0] != '{' {
		return nil, nil
	}
	var m map[string]json.RawMessage
	e = json.Unmarshal(value, &m)
	return m, e
}
func decodeEndpoints(raw []byte) ([]Endpoint, error) {
	fields, e := serdejson.Parse(append(append([]byte(`{"endpoints":`), raw...), '}'), serdejson.Schema{Name: "Endpoints", Fields: []serdejson.Field{{Name: "endpoints", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &endpointSchema}}}})
	if e != nil {
		return nil, e
	}
	var out []Endpoint
	err := json.Unmarshal(fields["endpoints"], &out)
	return out, err
}
func stringValue(raw json.RawMessage) string { var s string; _ = json.Unmarshal(raw, &s); return s }
func rawNull(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
func parseTimestamp(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", raw, e)}
	}
	return v, nil
}

// InputSchema supplies the exact ordered Serde input contract to the HTTP extractor.
// Returning a fresh schema and field slice prevents callers changing the domain decoder.
func InputSchema() serdejson.Schema {
	s := inputSchema
	s.Fields = append([]serdejson.Field(nil), s.Fields...)
	endpoint := endpointSchema
	endpoint.Fields = append([]serdejson.Field(nil), endpoint.Fields...)
	element := *s.Fields[2].Element
	element.Schema = &endpoint
	s.Fields[2].Element = &element
	return s
}
