// Package connectioncmd builds saved profile CLI commands without launching any
// client. Password channels and validation mirror otto-connections/builders.rs.
package connectioncmd

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/sshplan"
)

func invalid(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
func paramsObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var p map[string]json.RawMessage
	if len(raw) == 0 {
		return nil, nil
	}
	if e := json.Unmarshal(raw, &p); e != nil {
		var v any
		if e = json.Unmarshal(raw, &v); e != nil {
			return nil, invalid("invalid connection params: " + e.Error())
		}
		return nil, nil
	}
	return p, nil
}
func optString(p map[string]json.RawMessage, key string) (string, bool) {
	var s string
	if e := json.Unmarshal(p[key], &s); e != nil || s == "" {
		return "", false
	}
	return s, true
}
func port(p map[string]json.RawMessage, kind string) (*uint16, error) {
	raw, ok := p["port"]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	s := string(raw)
	if strings.HasPrefix(s, "\"") {
		var v string
		if e := json.Unmarshal(raw, &v); e != nil {
			return nil, invalid(kind + ": param 'port' must be a port number")
		}
		if v == "" {
			return nil, nil
		}
		s = strings.TrimPrefix(v, "+")
	}
	valid := s != ""
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			valid = false
			break
		}
	}
	if valid {
		if n, e := strconv.ParseUint(s, 10, 16); e == nil && n > 0 {
			v := uint16(n)
			return &v, nil
		}
	}
	return nil, invalid(kind + ": param 'port' must be a port number")
}
func rejectOptionLike(kind, key, s string) error {
	bad := strings.HasPrefix(s, "-")
	for _, c := range s {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			bad = true
			break
		}
	}
	if bad {
		return invalid(kind + ": param '" + key + "' must not start with '-' or contain whitespace")
	}
	return nil
}
func rejectControlChars(kind, key, s string) error {
	for _, c := range s {
		if unicode.IsControl(c) {
			return invalid(kind + ": param '" + key + "' must not contain control characters")
		}
	}
	return nil
}
func loginShell(options sshplan.TerminalOptions) sshplan.CommandSpec {
	s, _ := sshplan.BuildSSHCommand(json.RawMessage(`{}`), options)
	return s
}
func wrapJump(p map[string]json.RawMessage, spec sshplan.CommandSpec, kind string, options sshplan.TerminalOptions) (sshplan.CommandSpec, error) {
	jump, ok := optString(p, "jump")
	if !ok {
		return spec, nil
	}
	if e := rejectOptionLike(kind, "jump", jump); e != nil {
		return sshplan.CommandSpec{}, e
	}
	args := []string{"-t", "-o", "StrictHostKeyChecking=accept-new"}
	args = append(args, sshplan.KeepaliveOptions(options.UserConfig)...)
	if identity, ok := optString(p, "identity_file"); ok {
		args = append(args, "-i", identity)
	}
	args = append(args, jump, "--", quoteWord(spec.Program))
	for _, a := range spec.Args {
		args = append(args, quoteWord(a))
	}
	return sshplan.CommandSpec{Program: "ssh", Args: args, Env: make([][2]string, 0)}, nil
}
func mongoHasInlinePassword(uri string) bool {
	scheme := strings.Index(uri, "://")
	if scheme < 0 {
		return false
	}
	rest := uri[scheme+3:]
	if cut := strings.IndexAny(rest, "/?#"); cut >= 0 {
		rest = rest[:cut]
	}
	at := strings.LastIndexByte(rest, '@')
	if at < 0 {
		return false
	}
	colon := strings.IndexByte(rest[:at], ':')
	return colon >= 0 && colon+1 < at
}
func encodePassword(password string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for i := 0; i < len(password); i++ {
		b := password[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-._~", rune(b)) {
			out.WriteByte(b)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[b>>4])
			out.WriteByte(hex[b&15])
		}
	}
	return out.String()
}

// numberText preserves integer precision and serde_json 1.0.151's zmij f64
// display policy. Only numeric custom placeholders use f64, just as source does.
func numberText(raw string) (string, error) {
	if !strings.ContainsAny(raw, ".eE") && raw != "-0" {
		if strings.HasPrefix(raw, "-") {
			if n, e := strconv.ParseInt(raw, 10, 64); e == nil {
				return strconv.FormatInt(n, 10), nil
			}
		} else if n, e := strconv.ParseUint(raw, 10, 64); e == nil {
			return strconv.FormatUint(n, 10), nil
		}
	}
	f, e := strconv.ParseFloat(raw, 64)
	if e != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return "", invalid("invalid connection params: number out of range")
	}
	expText := strconv.FormatFloat(f, 'e', -1, 64)
	i := strings.IndexByte(expText, 'e')
	exp, _ := strconv.Atoi(expText[i+1:])
	if exp >= -5 && exp <= 15 {
		s := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return s, nil
	}
	sign := ""
	if exp >= 0 {
		sign = "+"
	}
	return expText[:i] + "e" + sign + strconv.Itoa(exp), nil
}
func primitiveText(raw json.RawMessage) (string, bool, error) {
	s := strings.TrimSpace(string(raw))
	if len(s) > 0 && s[0] == '"' {
		var v string
		if e := json.Unmarshal(raw, &v); e != nil {
			return "", false, e
		}
		return v, true, nil
	}
	if s == "true" || s == "false" {
		return s, true, nil
	}
	if s != "" && (s[0] == '-' || s[0] >= '0' && s[0] <= '9') {
		v, e := numberText(s)
		return v, true, e
	}
	return "", false, nil
}

// BuildCommand returns a CLI spec plus source warn_argv. The caller owns
// authorization, secret retrieval, process spawning and first-command delivery.
func BuildCommand(conn connectionsrepo.Connection, secret *string, options sshplan.TerminalOptions) (sshplan.CommandSpec, bool, error) {
	p, e := paramsObject(conn.Params)
	if e != nil {
		return sshplan.CommandSpec{}, false, e
	}
	spec := sshplan.CommandSpec{Env: make([][2]string, 0)}
	switch conn.Kind {
	case connectionsrepo.SSH:
		s, e := sshplan.BuildSSHCommand(conn.Params, options)
		if e != nil {
			return s, false, e
		}
		if _, ok := optString(p, "host"); ok {
			if _, e := port(p, "ssh"); e != nil {
				return sshplan.CommandSpec{}, false, e
			}
		}
		return s, false, nil
	case connectionsrepo.Mysql, connectionsrepo.Redis, connectionsrepo.Postgres, connectionsrepo.Clickhouse:
		host, ok := optString(p, "host")
		if !ok {
			return loginShell(options), false, nil
		}
		if e := rejectControlChars(conn.Kind.String(), "host", host); e != nil {
			return sshplan.CommandSpec{}, false, e
		}
		if user, ok := optString(p, "user"); ok {
			if e := rejectControlChars(conn.Kind.String(), "user", user); e != nil {
				return sshplan.CommandSpec{}, false, e
			}
		}
		spec.Args = []string{"-h", host}
		n, e := port(p, conn.Kind.String())
		if e != nil {
			return sshplan.CommandSpec{}, false, e
		}
		warn := false
		switch conn.Kind {
		case connectionsrepo.Mysql:
			spec.Program = "mysql"
			if n != nil {
				spec.Args = append(spec.Args, "-P", strconv.Itoa(int(*n)))
			}
			if user, ok := optString(p, "user"); ok {
				spec.Args = append(spec.Args, "-u", user)
			}
			_, jump := optString(p, "jump")
			if secret != nil && jump {
				spec.Args = append(spec.Args, "-p")
			} else if secret != nil {
				spec.Env = append(spec.Env, [2]string{"MYSQL_PWD", *secret})
			}
			if db, ok := optString(p, "db"); ok {
				spec.Args = append(spec.Args, "--database="+db)
			}
		case connectionsrepo.Redis:
			spec.Program = "redis-cli"
			if n != nil {
				spec.Args = append(spec.Args, "-p", strconv.Itoa(int(*n)))
			}
			if db, ok := optString(p, "db"); ok {
				spec.Args = append(spec.Args, "-n", db)
			}
			if secret != nil {
				spec.Env = append(spec.Env, [2]string{"REDISCLI_AUTH", *secret})
			}
		case connectionsrepo.Postgres:
			spec.Program = "psql"
			if n != nil {
				spec.Args = append(spec.Args, "-p", strconv.Itoa(int(*n)))
			}
			if user, ok := optString(p, "user"); ok {
				spec.Args = append(spec.Args, "-U", user)
			}
			db, ok := optString(p, "db")
			if !ok {
				db, ok = optString(p, "database")
			}
			if ok {
				spec.Args = append(spec.Args, "-d", db)
			}
			if secret != nil {
				spec.Env = append(spec.Env, [2]string{"PGPASSWORD", *secret})
			}
		case connectionsrepo.Clickhouse:
			spec.Program = "clickhouse-client"
			if n != nil {
				spec.Args = append(spec.Args, "--port", strconv.Itoa(int(*n)))
			}
			if user, ok := optString(p, "user"); ok {
				spec.Args = append(spec.Args, "-u", user)
			}
			if secret != nil {
				spec.Args = append(spec.Args, "--password", *secret)
				warn = true
			}
			if db, ok := optString(p, "db"); ok {
				spec.Args = append(spec.Args, "-d", db)
			}
		}
		spec, e = wrapJump(p, spec, conn.Kind.String(), options)
		return spec, warn, e
	case connectionsrepo.Mongodb:
		template, ok := optString(p, "conn_string")
		if !ok {
			if host, hasHost := optString(p, "host"); hasHost {
				if e := rejectControlChars("mongodb", "host", host); e != nil {
					return sshplan.CommandSpec{}, false, e
				}
				if _, e := port(p, "mongodb"); e != nil {
					return sshplan.CommandSpec{}, false, e
				}
			}
			if user, hasUser := optString(p, "user"); hasUser {
				if e := rejectControlChars("mongodb", "user", user); e != nil {
					return sshplan.CommandSpec{}, false, e
				}
			}
			return loginShell(options), false, nil
		}
		if strings.HasPrefix(strings.TrimLeftFunc(template, unicode.IsSpace), "-") {
			return spec, false, invalid("mongodb: param 'conn_string' must not start with '-'")
		}
		if e := rejectControlChars("mongodb", "conn_string", template); e != nil {
			return spec, false, e
		}
		warn := strings.Contains(template, "{secret}") || mongoHasInlinePassword(template)
		if strings.Contains(template, "{secret}") {
			if secret == nil {
				return spec, false, invalid("mongodb conn_string references {secret} but no secret is stored")
			}
			template = strings.ReplaceAll(template, "{secret}", encodePassword(*secret))
		}
		spec.Program = "mongosh"
		spec.Args = []string{template}
		return spec, warn, nil
	case connectionsrepo.Custom:
		template, ok := optString(p, "command_template")
		if !ok {
			return loginShell(options), false, nil
		}
		rendered := template
		keys := make([]string, 0, len(p))
		for k := range p {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if key == "command_template" {
				continue
			}
			placeholder := "{" + key + "}"
			if !strings.Contains(rendered, placeholder) {
				continue
			}
			value, ok, e := primitiveText(p[key])
			if e != nil {
				return spec, false, e
			}
			if ok {
				rendered = strings.ReplaceAll(rendered, placeholder, value)
			}
		}
		if strings.Contains(rendered, "{secret}") {
			if secret == nil {
				return spec, false, invalid("custom command references {secret} but no secret is stored")
			}
			rendered = strings.ReplaceAll(rendered, "{secret}", *secret)
		}
		words, e := splitWords(rendered)
		if e != nil {
			return spec, false, invalid("custom command parse error: " + e.Error())
		}
		if len(words) == 0 {
			return spec, false, invalid("custom command is empty")
		}
		spec.Program = words[0]
		spec.Args = words[1:]
		return spec, false, nil
	default:
		return spec, false, invalid("unknown connection kind")
	}
}

// Validate is the create/update shape check. Credentials may be added later;
// source intentionally supplies a pretend password independent of hasSecret.
func Validate(kind connectionsrepo.ConnectionKind, params json.RawMessage, _ bool) error {
	secret := "x"
	_, _, e := BuildCommand(connectionsrepo.Connection{Kind: kind, Params: params}, &secret, sshplan.TerminalOptions{})
	if e != nil {
		return e
	}
	_, e = sshplan.NestedTunnelConfig(params)
	return e
}
