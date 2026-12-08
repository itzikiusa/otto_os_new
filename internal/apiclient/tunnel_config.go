package apiclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
)

// sshConfigFromConnection is the API engine's source parser, before native
// sshplan validation. In particular numeric zero is parsed here, and rejected
// later by the real native command builder, preserving that error boundary.
func sshConfigFromConnection(conn connectionsrepo.Connection) (sshplan.TunnelConfig, error) {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(conn.Params, &fields)
	stringField := func(name string) string { var s string; _ = json.Unmarshal(fields[name], &s); return s }
	host, user := stringField("host"), stringField("user")
	if host == "" {
		return sshplan.TunnelConfig{}, fmt.Errorf("SSH connection '%s' has no host", conn.Name)
	}
	if user == "" {
		return sshplan.TunnelConfig{}, fmt.Errorf("SSH connection '%s' has no user — required to use it as an API tunnel", conn.Name)
	}
	config := sshplan.TunnelConfig{Host: host, User: user, Port: 22}
	raw := bytes.TrimSpace(fields["port"])
	if len(raw) > 0 && string(raw) != "null" {
		var text string
		if raw[0] == '"' {
			if err := json.Unmarshal(raw, &text); err != nil {
				return config, fmt.Errorf("SSH connection '%s' has an invalid port", conn.Name)
			}
			if text == "" {
				text = "22"
			}
			text = strings.TrimPrefix(text, "+")
		} else {
			text = string(raw)
		}
		// Rust u16::from_str accepts only ASCII digits and a single leading plus;
		// serde Number::as_u64 additionally rejects floating-point JSON tokens.
		valid := text != ""
		for _, c := range text {
			if c < '0' || c > '9' {
				valid = false
			}
		}
		value, err := strconv.ParseUint(text, 10, 16)
		if !valid || err != nil {
			return config, fmt.Errorf("SSH connection '%s' has an invalid port", conn.Name)
		}
		config.Port = uint16(value)
	}
	if identity := stringField("identity_file"); identity != "" {
		config.IdentityFile = &identity
	}
	return config, nil
}
