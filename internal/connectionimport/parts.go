package connectionimport

import (
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/connectionsrepo"
	"otto/internal/orderedjson"
	"otto/internal/rustfloat"
	"strconv"
	"strings"
)

type JDBCParts struct {
	Scheme, Host string
	Port         *uint16
	DB           *string
}

func ParseJDBCURL(url string) *JDBCParts {
	rest := strings.TrimPrefix(strings.TrimSpace(url), "jdbc:")
	scheme, after, ok := strings.Cut(rest, "://")
	if !ok {
		return nil
	}
	scheme = strings.TrimSpace(scheme)
	if scheme == "" {
		return nil
	}
	end := strings.IndexAny(after, "/?")
	if end < 0 {
		end = len(after)
	}
	authority := after[:end]
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		authority = authority[i+1:]
	}
	first, _, _ := strings.Cut(authority, ",")
	host, port := splitHostPort(first)
	if host == "" {
		return nil
	}
	var db *string
	if strings.HasPrefix(after[end:], "/") {
		value := after[end+1:]
		if i := strings.IndexAny(value, "?;"); i >= 0 {
			value = value[:i]
		}
		value = strings.TrimSpace(value)
		if value != "" {
			db = &value
		}
	}
	return &JDBCParts{scheme, host, port, db}
}
func splitHostPort(raw string) (string, *uint16) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "[") {
		rest := s[1:]
		if h, p, ok := strings.Cut(rest, "]:"); ok {
			return h, u16(p)
		}
		return strings.TrimRight(rest, "]"), nil
	}
	if i := strings.LastIndexByte(s, ':'); i > 0 && i+1 < len(s) {
		p := s[i+1:]
		digits := true
		for _, c := range p {
			if c < '0' || c > '9' {
				digits = false
				break
			}
		}
		if digits {
			return s[:i], u16(p)
		}
	}
	return s, nil
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func KindForEngine(token string) (connectionsrepo.ConnectionKind, error) {
	t := asciiLower(token)
	for _, pair := range []struct {
		parts []string
		kind  connectionsrepo.ConnectionKind
	}{{[]string{"clickhouse"}, connectionsrepo.Clickhouse}, {[]string{"mongo"}, connectionsrepo.Mongodb}, {[]string{"redis"}, connectionsrepo.Redis}, {[]string{"mariadb", "mysql"}, connectionsrepo.Mysql}, {[]string{"postgre", "postgis"}, connectionsrepo.Postgres}} {
		for _, s := range pair.parts {
			if strings.Contains(t, s) {
				return pair.kind, nil
			}
		}
	}
	for _, pair := range []struct {
		parts []string
		name  string
	}{{[]string{"sqlserver", "mssql", "microsoft"}, "SQL Server"}, {[]string{"oracle"}, "Oracle"}, {[]string{"sqlite"}, "SQLite"}} {
		for _, s := range pair.parts {
			if strings.Contains(t, s) {
				return "", fmt.Errorf("%s is not supported by Otto", pair.name)
			}
		}
	}
	return "", fmt.Errorf("engine '%s' is not supported by Otto", token)
}
func ptr16(v uint16) *uint16 { return &v }
func JSONPort(value any) *uint16 {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		s := strings.TrimSpace(v)
		if p := u16(s); p != nil {
			return p
		}
		f, ok := rustfloat.Parse(s)
		if !ok {
			return nil
		}
		if math.IsNaN(f) || f <= 0 {
			return ptr16(0)
		}
		if f >= 65535 {
			return ptr16(65535)
		}
		return ptr16(uint16(f))
	case json.Number:
		// Parse original numeric JSON once through the source Value semantics.
		if u, e := strconv.ParseUint(string(v), 10, 64); e == nil {
			if u > 65535 {
				return nil
			}
			return ptr16(uint16(u))
		}
		parsed, e := orderedjson.Decode([]byte(v))
		if e != nil {
			return nil
		}
		if _, same := parsed.(json.Number); same {
			f, e := strconv.ParseFloat(string(v), 64)
			if e != nil {
				return nil
			}
			return JSONPort(f)
		}
		return JSONPort(parsed)
	case float64:
		// Number -> f64 as u64 -> checked u16 differs intentionally from a
		// string's f64 as u16 saturating cast (e.g. 65536 vs "65536").
		if math.IsNaN(v) || v <= 0 {
			return ptr16(0)
		}
		if v >= 65536 {
			return nil
		}
		return ptr16(uint16(v))
	case int:
		return JSONPort(int64(v))
	case int64:
		if v < 0 {
			return ptr16(0)
		}
		if v > 65535 {
			return nil
		}
		return ptr16(uint16(v))
	case uint64:
		if v > 65535 {
			return nil
		}
		return ptr16(uint16(v))
	case uint16:
		return ptr16(v)
	}
	return nil
}
func get(v any, key string) (any, bool) {
	o, ok := v.(*orderedjson.Object)
	if !ok {
		return nil, false
	}
	return o.Get(key)
}
func at(v any, keys ...string) any {
	for _, key := range keys {
		v, _ = get(v, key)
	}
	return v
}
func asString(v any) string { s, _ := v.(string); return s }
func stringPointer(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}
func presentString(v any) *string {
	p := stringPointer(v)
	if p != nil && *p != "" {
		return p
	}
	return nil
}

type sshTunnel struct {
	host           string
	port           *uint16
	user, identity *string
}

func sshBlock(s *sshTunnel) *orderedjson.Object {
	o := orderedjson.New()
	o.Set("host", s.host)
	if s.port != nil {
		o.Set("port", uint64(*s.port))
	}
	if s.user != nil {
		o.Set("user", *s.user)
	}
	if s.identity != nil {
		o.Set("identity_file", *s.identity)
	}
	return o
}
func mongoURI(scheme string, user *string, hosts []string, db *string, options [][2]string) string {
	var b strings.Builder
	b.WriteString(scheme)
	b.WriteString("://")
	if user != nil && *user != "" {
		b.WriteString(*user)
		b.WriteString(":{secret}@")
	}
	b.WriteString(strings.Join(hosts, ","))
	b.WriteByte('/')
	if db != nil && *db != "" {
		b.WriteString(*db)
	}
	queries := []string{}
	for _, p := range options {
		if p[0] != "" && p[1] != "" {
			queries = append(queries, p[0]+"="+p[1])
		}
	}
	if len(queries) != 0 {
		b.WriteByte('?')
		b.WriteString(strings.Join(queries, "&"))
	}
	return b.String()
}
func buildDBParams(kind connectionsrepo.ConnectionKind, host string, port *uint16, user, db *string, ssh *sshTunnel, tls bool) *orderedjson.Object {
	p := orderedjson.New()
	switch kind {
	case connectionsrepo.Mongodb:
		h := host
		if port != nil {
			h += ":" + strconv.FormatUint(uint64(*port), 10)
		}
		p.Set("conn_string", mongoURI("mongodb", user, []string{h}, db, nil))
	case connectionsrepo.Redis:
		p.Set("host", host)
		if port != nil {
			p.Set("port", uint64(*port))
		}
		if db != nil {
			s := strings.TrimSpace(*db)
			s = strings.TrimPrefix(s, "+")
			if n, e := strconv.ParseUint(s, 10, 64); e == nil {
				p.Set("db", n)
			}
		}
	default:
		p.Set("host", host)
		if port != nil {
			p.Set("port", uint64(*port))
		}
		if user != nil && *user != "" {
			p.Set("user", *user)
		}
		if db != nil && *db != "" {
			p.Set("db", *db)
		}
	}
	if ssh != nil {
		p.Set("ssh", sshBlock(ssh))
	}
	if tls {
		p.Set("tls", tlsBlock("required", false, nil))
	}
	return p
}
func unsupported(source ImportSource, name, note string) ParsedConnection {
	return ParsedConnection{Source: source, Name: name, Params: orderedjson.New(), Note: &note}
}
func Dedupe(rows []ParsedConnection) []ParsedConnection {
	seen := map[string]bool{}
	out := []ParsedConnection{}
	for _, r := range rows {
		b, e := orderedjson.Marshal(r.Params)
		if e != nil {
			out = append(out, r)
			continue
		}
		key := r.Name + "|" + string(b)
		if !seen[key] {
			seen[key] = true
			out = append(out, r)
		}
	}
	return out
}
func DedupeWarnings(warnings []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, w := range warnings {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}
