package sshplan

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
)

// CommandSpec mirrors otto-pty's process specification. Env retains pair order.
type CommandSpec struct {
	Program string
	Args    []string
	Cwd     *string
	Env     [][2]string
}

// TerminalOptions supplies the source's SHELL and ~/.ssh/config inputs without
// ambient filesystem/environment access during command planning. Integrators
// must pass the user's own values, including files outside the workspace.
type TerminalOptions struct {
	Shell      string
	UserConfig *string
}

func optString(p map[string]json.RawMessage, key string) (string, bool) {
	var s string
	if e := json.Unmarshal(p[key], &s); e != nil || s == "" {
		return "", false
	}
	return s, true
}
func optionalPort(p map[string]json.RawMessage, key, kind string) (*uint16, error) {
	raw, ok := p[key]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	s := string(raw)
	if strings.HasPrefix(s, "\"") {
		var text string
		if e := json.Unmarshal(raw, &text); e == nil {
			if text == "" {
				return nil, nil
			}
			s = strings.TrimPrefix(text, "+")
		} else {
			s = ""
		}
	}
	valid := s != ""
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			valid = false
			break
		}
	}
	if valid {
		if n, e := strconv.ParseUint(s, 10, 16); e == nil {
			v := uint16(n)
			return &v, nil
		}
	}
	return nil, core.Error{Kind: core.Invalid, Detail: kind + ": param '" + key + "' must be a port number"}
}
func rejectOptionLike(kind, key, value string) error {
	bad := strings.HasPrefix(value, "-")
	for _, c := range value {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			bad = true
			break
		}
	}
	if bad {
		return core.Error{Kind: core.Invalid, Detail: kind + ": param '" + key + "' must not start with '-' or contain whitespace"}
	}
	return nil
}

// KeepaliveOptions defers to any mention in ssh_config, even under a Host block;
// this intentionally matches source behavior rather than interpreting ssh_config.
func KeepaliveOptions(config *string) []string {
	mentioned := func(key string) bool {
		if config == nil {
			return false
		}
		for _, line := range strings.Split(*config, "\n") {
			line = strings.TrimLeftFunc(line, unicode.IsSpace)
			end := strings.IndexFunc(line, func(r rune) bool { return unicode.IsSpace(r) || r == '=' })
			if end >= 0 {
				line = line[:end]
			}
			ascii := true
			for i := 0; i < len(line); i++ {
				if line[i] >= 128 {
					ascii = false
					break
				}
			}
			if ascii && strings.EqualFold(line, key) {
				return true
			}
		}
		return false
	}
	out := make([]string, 0, 4)
	for _, pair := range [][2]string{{"ServerAliveInterval", "15"}, {"ServerAliveCountMax", "2"}} {
		if !mentioned(pair[0]) {
			out = append(out, "-o", pair[0]+"="+pair[1])
		}
	}
	return out
}
func BuildSSHCommand(params json.RawMessage, options TerminalOptions) (CommandSpec, error) {
	var p map[string]json.RawMessage
	// Non-object JSON has no properties in serde_json::Value::get and falls back
	// to a shell. Invalid JSON is outside the source Value input domain.
	if len(params) > 0 && string(params) != "null" {
		if e := json.Unmarshal(params, &p); e != nil {
			var v any
			if e = json.Unmarshal(params, &v); e != nil {
				return CommandSpec{}, core.Error{Kind: core.Invalid, Detail: "invalid connection params: " + e.Error()}
			}
			p = nil
		}
	}
	host, ok := optString(p, "host")
	if !ok {
		shell := options.Shell
		if shell == "" {
			shell = "bash"
		}
		return CommandSpec{Program: shell, Args: []string{"-l"}, Env: make([][2]string, 0)}, nil
	}
	if e := rejectOptionLike("ssh", "host", host); e != nil {
		return CommandSpec{}, e
	}
	args := []string{"-o", "StrictHostKeyChecking=accept-new"}
	args = append(args, KeepaliveOptions(options.UserConfig)...)
	if identity, ok := optString(p, "identity_file"); ok {
		args = append(args, "-i", identity)
	}
	port, e := optionalPort(p, "port", "ssh")
	if e != nil {
		return CommandSpec{}, e
	}
	if port != nil {
		args = append(args, "-p", strconv.Itoa(int(*port)))
	}
	if jump, ok := optString(p, "jump"); ok {
		if e = rejectOptionLike("ssh", "jump", jump); e != nil {
			return CommandSpec{}, e
		}
		args = append(args, "-J", jump)
	}
	destination := host
	if user, ok := optString(p, "user"); ok {
		if e = rejectOptionLike("ssh", "user", user); e != nil {
			return CommandSpec{}, e
		}
		destination = user + "@" + host
	}
	args = append(args, "--", destination)
	return CommandSpec{Program: "ssh", Args: args, Env: make([][2]string, 0)}, nil
}

// SecretReader is implemented by the host's secret store. A missing reference
// value is distinct from a failed Keychain operation, matching Option<String>.
type SecretReader interface {
	Get(context.Context, string) (*string, error)
}

func FetchSecret(ctx context.Context, conn connectionsrepo.Connection, secrets SecretReader) (*string, error) {
	if conn.SecretRef == nil {
		return nil, nil
	}
	return secrets.Get(ctx, *conn.SecretRef)
}

// PlanSavedSSH preserves the source open path's optional secret lookup even
// though SSH auth itself uses ssh-agent/identity files and ignores this value.
// Authorization and session spawning belong to the host execution boundary.
func PlanSavedSSH(ctx context.Context, conn connectionsrepo.Connection, secrets SecretReader, options TerminalOptions) (CommandSpec, error) {
	if conn.Kind != connectionsrepo.SSH {
		return CommandSpec{}, core.Error{Kind: core.Invalid, Detail: "SSH command planning requires an SSH connection"}
	}
	if _, e := FetchSecret(ctx, conn, secrets); e != nil {
		return CommandSpec{}, e
	}
	return BuildSSHCommand(conn.Params, options)
}
