// Package connectionexport prepares portable connection files in memory only.
// It never reads key files, writes exports, or logs profile/credential contents.
package connectionexport

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Profile struct {
	Record   *orderedjson.Object
	Password *string
}
type Format struct {
	ID                 string   `json:"id"`
	Label              string   `json:"label"`
	Kinds              []string `json:"kinds"`
	PasswordSupport    string   `json:"password_support"`
	Description        string   `json:"description"`
	ImportInstructions string   `json:"import_instructions"`
}
type File struct {
	Name    string `json:"name"`
	MIME    string `json:"mime"`
	Content string `json:"content"`
}
type SkippedProfile struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}
type Result struct {
	Format              string           `json:"format"`
	TotalConnections    uint             `json:"total_connections"`
	ExportedConnections uint             `json:"exported_connections"`
	ContainsPasswords   bool             `json:"contains_passwords"`
	Files               []File           `json:"files"`
	Skipped             []SkippedProfile `json:"skipped"`
	Warnings            []string         `json:"warnings"`
	ImportInstructions  string           `json:"import_instructions"`
}

//go:embed formats.json
var formatJSON []byte

func Formats() []Format {
	var out []Format
	if e := json.Unmarshal(formatJSON, &out); e != nil {
		panic("invalid embedded connection export catalog")
	}
	return out
}
func invalid(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
func object(pairs ...any) *orderedjson.Object {
	o := orderedjson.New()
	for i := 0; i < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}
func get(v any, k string) any {
	if o, ok := v.(*orderedjson.Object); ok {
		x, _ := o.Get(k)
		return x
	}
	return nil
}
func field(v any, k string) string {
	x := get(v, k)
	switch v := x.(type) {
	case string:
		return v
	case json.Number:
		return string(v)
	case float64:
		b, _ := orderedjson.Marshal(v)
		return string(b)
	}
	return ""
}
func database(p any) string {
	if db := field(p, "db"); db != "" {
		return db
	}
	return field(p, "database")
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
func sensitive(key string) bool {
	k := asciiLower(key)
	for _, s := range []string{"password", "passwd", "secret", "token", "credential", "authorization", "cookie", "private_key", "privatekey", "client_key", "apikey", "api_key", "access_key"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}
func opaque(key string) bool {
	k := asciiLower(key)
	return strings.Contains(k, "keychain") || sensitive(k) && strings.HasSuffix(k, "_ref")
}
func decodeKey(raw string) (string, bool) {
	v, e := url.PathUnescape(raw)
	return v, e == nil && utf8.ValidString(v)
}
func withoutURICredentials(uri string) string {
	out := uri
	scheme := strings.Index(out, "://")
	if scheme < 0 {
		return out
	}
	start := scheme + 3
	end := len(out)
	if n := strings.IndexAny(out[start:], "/?#"); n >= 0 {
		end = start + n
	}
	if at := strings.LastIndexByte(out[start:end], '@'); at >= 0 {
		at += start
		if colon := strings.IndexByte(out[start:at], ':'); colon >= 0 {
			colon += start
			out = out[:colon] + out[at:]
		}
	}
	if q := strings.IndexByte(out, '?'); q >= 0 {
		query := []string{}
		for _, pair := range strings.Split(out[q+1:], "&") {
			key, ok := decodeKey(strings.SplitN(pair, "=", 2)[0])
			if ok && !sensitive(key) {
				query = append(query, pair)
			}
		}
		out = out[:q]
		if len(query) > 0 {
			out += "?" + strings.Join(query, "&")
		}
	}
	return out
}
func sanitize(value any, include bool) any {
	switch v := value.(type) {
	case *orderedjson.Object:
		if _, ok := v.Get("$secret"); ok {
			return orderedjson.New()
		}
		out := orderedjson.New()
		v.Range(func(k string, x any) bool {
			if !opaque(k) && (include || !sensitive(k)) {
				out.Set(k, x)
			}
			return true
		})
		pair := sensitive(field(out, "name")) || sensitive(field(out, "key"))
		if !include && pair {
			out.Remove("value")
		}
		out.Range(func(k string, x any) bool { out.Set(k, sanitize(x, include)); return true })
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = sanitize(x, include)
		}
		return out
	case string:
		if strings.HasPrefix(v, "keychain:") || strings.HasPrefix(v, "secret:") || strings.HasPrefix(v, "otto-keychain:") {
			return ""
		}
		if !include {
			v = withoutURICredentials(v)
			if strings.Contains(v, "PRIVATE KEY-----") || strings.HasPrefix(asciiLower(v), "bearer ") || strings.HasPrefix(asciiLower(v), "basic ") {
				return ""
			}
		}
		return v
	default:
		return value
	}
}
func port(p any, def uint16) (uint16, error) {
	v := get(p, "port")
	if v != nil {
		switch v.(type) {
		case string, json.Number, float64:
		default:
			return 0, invalid("Invalid connection port")
		}
	}
	s := field(p, "port")
	if s == "" {
		return def, nil
	}
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" || strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0, invalid("Invalid connection port")
	}
	n, e := strconv.ParseUint(s, 10, 16)
	if e != nil || n == 0 {
		return 0, invalid("Invalid connection port")
	}
	return uint16(n), nil
}
func host(p any) (string, error) {
	h := field(p, "host")
	if h == "" || strings.ContainsAny(h, "/?#@") || strings.IndexFunc(h, unicode.IsControl) >= 0 {
		return "", invalid("A direct hostname is required")
	}
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		return "[" + h + "]", nil
	}
	return h, nil
}
func tlsMode(p any) string {
	if get(p, "tls") == nil && get(p, "secure") == true {
		return "required"
	}
	return field(get(p, "tls"), "mode")
}
func tlsEnabled(p any) bool {
	switch tlsMode(p) {
	case "", "disabled", "disable":
		return false
	}
	return true
}
func tlsVerify(p any) bool {
	if b, ok := get(get(p, "tls"), "verify").(bool); ok {
		return b
	}
	return true
}
func nativeSupported(f string, p any) error {
	switch tlsMode(p) {
	case "", "disabled", "disable", "required", "require", "preferred", "prefer":
	default:
		return invalid("Unrecognized TLS mode requires Otto JSON/CSV")
	}
	if tls := get(p, "tls"); tls != nil {
		if _, ok := tls.(*orderedjson.Object); !ok {
			return invalid("Legacy TLS options require normalization before native export; use Otto JSON/CSV")
		}
	}
	if ssl := get(p, "ssl"); ssl != nil && ssl != false {
		return invalid("Legacy TLS options require normalization before native export; use Otto JSON/CSV")
	}
	_, sshObject := get(p, "ssh").(*orderedjson.Object)
	if field(p, "jump") != "" || sshObject && get(get(p, "ssh"), "enabled") != false {
		return invalid("SSH transport is not representable in this format; use Otto JSON/CSV")
	}
	if f != "redisinsight" {
		for _, k := range []string{"ca_cert", "client_cert", "client_key", "server_name"} {
			if field(get(p, "tls"), k) != "" {
				return invalid("Inline certificates or custom TLS server names require Otto JSON/CSV")
			}
		}
	}
	if f == "redisinsight" {
		for _, k := range []string{"sentinel", "sentinels", "cluster", "cluster_nodes"} {
			if v := get(p, k); v != nil && v != false {
				return invalid("Sentinel/cluster transport requires Otto JSON/CSV")
			}
		}
	}
	return nil
}
func encodePassword(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", rune(c)) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}
func extractPassword(uri string) (template, password string, found bool, err error) {
	scheme := strings.Index(uri, "://")
	if scheme < 0 {
		return
	}
	start := scheme + 3
	end := len(uri)
	if n := strings.IndexAny(uri[start:], "/?#"); n >= 0 {
		end = start + n
	}
	at := strings.LastIndexByte(uri[start:end], '@')
	if at < 0 {
		return
	}
	at += start
	colon := strings.IndexByte(uri[start:at], ':')
	if colon < 0 {
		return
	}
	colon += start
	raw := uri[colon+1 : at]
	if raw == "{secret}" {
		return
	}
	password, err = url.PathUnescape(raw)
	if err != nil {
		return "", "", false, invalid("invalid percent encoding in URI password")
	}
	if !utf8.ValidString(password) {
		return "", "", false, invalid("URI password must be UTF-8")
	}
	if password == "{secret}" {
		return "", "", false, nil
	}
	return uri[:colon+1] + "{secret}" + uri[at:], password, true, nil
}
func mongoURI(record any, password *string, include bool) (string, error) {
	p := get(record, "params")
	uri := field(p, "conn_string")
	built := uri == ""
	if built {
		h, e := host(p)
		if e != nil {
			return "", e
		}
		po, e := port(p, 27017)
		if e != nil {
			return "", e
		}
		auth := ""
		if u := field(p, "user"); u != "" {
			auth = encodePassword(u) + "@"
		}
		uri = fmt.Sprintf("mongodb://%s%s:%d/%s", auth, h, po, encodePassword(database(p)))
	}
	if !strings.HasPrefix(uri, "mongodb://") && !strings.HasPrefix(uri, "mongodb+srv://") {
		return "", invalid("MongoDB URI must use mongodb:// or mongodb+srv://")
	}
	if strings.IndexFunc(uri, unicode.IsControl) >= 0 {
		return "", invalid("MongoDB URI contains a line break or control character")
	}
	if include {
		if strings.Contains(uri, "{secret}") {
			if password == nil {
				return "", invalid("Saved MongoDB password is unavailable")
			}
			uri = strings.ReplaceAll(uri, "{secret}", encodePassword(*password))
		} else if password != nil {
			_, _, found, e := extractPassword(uri)
			if e != nil {
				return "", e
			}
			if !found {
				start := strings.Index(uri, "://") + 3
				end := len(uri)
				if n := strings.IndexAny(uri[start:], "/?#"); n >= 0 {
					end = start + n
				}
				if at := strings.LastIndexByte(uri[start:end], '@'); at >= 0 {
					at += start
					uri = uri[:at] + ":" + encodePassword(*password) + uri[at:]
				}
			}
		}
	} else {
		uri = withoutURICredentials(uri)
	}
	appendOption := func(s string) {
		if strings.Contains(uri, "?") {
			uri += "&"
		} else {
			uri += "?"
		}
		uri += s
	}
	if built && tlsEnabled(p) {
		appendOption("tls=true")
		if !tlsVerify(p) {
			uri += "&tlsAllowInvalidCertificates=true"
		}
	}
	if built {
		options := []string{}
		if field(p, "user") != "" {
			source := field(p, "auth_source")
			if source == "" {
				source = "admin"
			}
			options = append(options, "authSource="+encodePassword(source))
		}
		if replica := field(p, "replica_set"); replica != "" {
			options = append(options, "replicaSet="+encodePassword(replica))
		}
		if len(options) > 0 {
			appendOption(strings.Join(options, "&"))
		}
	}
	return uri, nil
}
func csvRow(values []string) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = "\"" + strings.ReplaceAll(v, "\"", "\"\"") + "\""
	}
	return strings.Join(out, ",") + "\r\n"
}
func ParseCSV(input string) ([][]string, error) {
	rows := [][]string{}
	row := []string{}
	var field strings.Builder
	quoted, closed := false, false
	runes := []rune(input)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if quoted {
			if c == '"' {
				if i+1 < len(runes) && runes[i+1] == '"' {
					i++
					field.WriteRune('"')
				} else {
					quoted = false
					closed = true
				}
			} else {
				field.WriteRune(c)
			}
			continue
		}
		switch {
		case c == '"' && field.Len() == 0 && !closed:
			quoted = true
		case c == ',':
			row = append(row, field.String())
			field.Reset()
			closed = false
		case c == '\r' || c == '\n':
			if c == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			row = append(row, field.String())
			field.Reset()
			rows = append(rows, row)
			row = []string{}
			closed = false
		case closed:
			return nil, invalid("Unexpected content after CSV quote")
		default:
			field.WriteRune(c)
		}
	}
	if quoted {
		return nil, invalid("Unterminated CSV quote")
	}
	if field.Len() > 0 || len(row) > 0 || closed {
		rows = append(rows, append(row, field.String()))
	}
	return rows, nil
}
func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;").Replace(s)
}
func xmlValue(k, v, kind string) string {
	return fmt.Sprintf("<value type=\"%s\" key=\"%s\">%s</value>", kind, xmlEscape(k), xmlEscape(v))
}
func compact(v any) (string, error) {
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return "", invalid("Could not serialize connection export")
	}
	return string(b), nil
}
func pretty(v any) (string, error) {
	raw, e := compact(v)
	if e != nil {
		return "", e
	}
	var b bytes.Buffer
	if e = json.Indent(&b, []byte(raw), "", "  "); e != nil {
		return "", invalid("Could not serialize connection export")
	}
	return b.String(), nil
}
func Render(format string, profiles []Profile, include bool) (Result, error) {
	var definition *Format
	for _, f := range Formats() {
		if f.ID == format {
			copy := f
			definition = &copy
			break
		}
	}
	if definition == nil {
		return Result{}, invalid("Unknown connection export format")
	}
	r := Result{Format: format, TotalConnections: uint(len(profiles)), Files: []File{}, Skipped: []SkippedProfile{}, Warnings: []string{}, ImportInstructions: definition.ImportInstructions}
	records := []any{}
	native := []any{}
	csv, uris := "", ""
	workbench := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<data grt_format=\"2.0\"><value type=\"list\" content-type=\"object\" content-struct-name=\"db.mgmt.Connection\">\n"
	if format == "csv" {
		csv = csvRow([]string{"id", "name", "kind", "workspace_id", "record_json"})
	}
	if strings.HasPrefix(format, "dbeaver_") {
		csv = csvRow([]string{"name", "host", "port", "server", "database", "url", "user", "password", "type"})
	}
	for _, input := range profiles {
		profile := Profile{orderedjson.Clone(input.Record).(*orderedjson.Object), input.Password}
		kind, id, name := field(profile.Record, "kind"), field(profile.Record, "id"), field(profile.Record, "name")
		operation := func() error {
			supported := false
			for _, k := range definition.Kinds {
				supported = supported || k == "*" || k == kind
			}
			if !supported {
				return invalid("Connection kind is not supported by this target")
			}
			if raw, ok := get(get(profile.Record, "params"), "conn_string").(string); ok {
				template, pw, found, e := extractPassword(raw)
				if e != nil && format != "json" && format != "csv" {
					return e
				}
				if e == nil && found {
					get(profile.Record, "params").(*orderedjson.Object).Set("conn_string", template)
					if profile.Password == nil {
						profile.Password = &pw
					}
				}
			}
			if format != "json" && format != "csv" {
				if e := nativeSupported(format, get(profile.Record, "params")); e != nil {
					return e
				}
			}
			record := sanitize(profile.Record, include).(*orderedjson.Object)
			if include && profile.Password != nil {
				record.Set("password", *profile.Password)
			}
			p := get(record, "params")
			switch format {
			case "json":
			case "csv":
				values := []string{}
				for _, k := range []string{"id", "name", "kind", "workspace_id"} {
					v, e := compact(get(record, k))
					if e != nil {
						return e
					}
					values = append(values, v)
				}
				v, e := compact(record)
				if e != nil {
					return e
				}
				csv += csvRow(append(values, v))
			case "nosqlbooster":
				uri, e := mongoURI(profile.Record, profile.Password, include)
				if e != nil {
					return e
				}
				uris += "// " + strings.NewReplacer("\r", " ", "\n", " ").Replace(name) + "\n" + uri + "\n"
			case "dbeaver_mysql", "dbeaver_mongodb":
				h, po, db, u := "", "", database(p), field(p, "user")
				var uri string
				if kind == "mysql" {
					var e error
					h, e = host(p)
					if e != nil {
						return e
					}
					n, e := port(p, 3306)
					if e != nil {
						return e
					}
					po = strconv.Itoa(int(n))
					mode := "DISABLED"
					switch tlsMode(p) {
					case "required", "require":
						mode = "REQUIRED"
						if tlsVerify(p) {
							mode = "VERIFY_IDENTITY"
						}
					case "preferred", "prefer":
						mode = "PREFERRED"
					}
					uri = "jdbc:mysql://" + h + ":" + po + "/" + encodePassword(db) + "?sslMode=" + mode
				} else {
					var e error
					uri, e = mongoURI(profile.Record, profile.Password, include)
					if e != nil {
						return e
					}
				}
				password := ""
				if include && profile.Password != nil {
					password = *profile.Password
				}
				csv += csvRow([]string{name, h, po, "", db, uri, u, password, field(record, "environment")})
			case "mysql_workbench":
				h, e := host(p)
				if e != nil {
					return e
				}
				h = strings.Trim(h, "[]")
				po, e := port(p, 3306)
				if e != nil {
					return e
				}
				mode := "0"
				switch tlsMode(p) {
				case "required", "require":
					mode = "2"
					if tlsVerify(p) {
						mode = "4"
					}
				case "preferred", "prefer":
					mode = "1"
				}
				workbench += fmt.Sprintf("<value type=\"object\" struct-name=\"db.mgmt.Connection\" id=\"%s\"><link type=\"object\" struct-name=\"db.mgmt.Driver\" key=\"driver\">com.mysql.rdbms.mysql.driver.native</link>%s<value type=\"dict\" key=\"parameterValues\">", xmlEscape(id), xmlValue("name", name, "string"))
				for _, v := range [][3]string{{"hostName", h, "string"}, {"port", strconv.Itoa(int(po)), "int"}, {"userName", field(p, "user"), "string"}, {"schema", database(p), "string"}, {"useSSL", mode, "int"}} {
					workbench += xmlValue(v[0], v[1], v[2])
				}
				workbench += "</value></value>\n"
			case "redisinsight":
				h, e := host(p)
				if e != nil {
					return e
				}
				h = strings.Trim(h, "[]")
				db := database(p)
				n := uint64(0)
				if db != "" {
					s := strings.TrimPrefix(db, "+")
					if s == "" || strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
						return invalid("Invalid Redis database index")
					}
					n, e = strconv.ParseUint(s, 10, 32)
					if e != nil {
						return invalid("Invalid Redis database index")
					}
				}
				po, e := port(p, 6379)
				if e != nil {
					return e
				}
				value := object("id", id, "name", name, "host", h, "port", uint64(po), "db", n, "username", field(p, "user"), "provider", "REDIS", "connectionType", "STANDALONE", "tls", tlsEnabled(p), "verifyServerCert", tlsVerify(p), "tlsServername", get(get(p, "tls"), "server_name"), "nameFromProvider", nil, "lastConnection", nil, "modules", []any{}, "compressor", "NONE")
				if include && profile.Password != nil {
					value.Set("password", *profile.Password)
				}
				for _, v := range [][2]string{{"ca_cert", "caCert"}, {"client_cert", "clientCert"}} {
					certificate := field(get(p, "tls"), v[0])
					if certificate != "" {
						cert := object("id", id+"-"+v[0], "name", name+" "+v[0], "certificate", certificate)
						if v[1] == "clientCert" && include {
							if key := field(get(p, "tls"), "client_key"); key != "" {
								cert.Set("key", key)
							}
						}
						value.Set(v[1], cert)
					}
				}
				native = append(native, value)
			}
			if include {
				if format == "json" || format == "csv" {
					r.ContainsPasswords = r.ContainsPasswords || !reflect.DeepEqual(record, sanitize(record, false))
				} else {
					r.ContainsPasswords = r.ContainsPasswords || profile.Password != nil || format == "redisinsight" && field(get(get(record, "params"), "tls"), "client_key") != "" && field(get(get(record, "params"), "tls"), "client_cert") != ""
				}
			}
			records = append(records, record)
			return nil
		}
		if e := operation(); e != nil {
			r.Skipped = append(r.Skipped, SkippedProfile{id, name, kind, e.Error()})
		} else {
			r.ExportedConnections++
		}
	}
	var file File
	var e error
	switch format {
	case "json":
		file = File{Name: "otto-connections.json", MIME: "application/json"}
		file.Content, e = pretty(object("format", "otto-connections", "version", uint64(1), "connections", records))
	case "csv":
		file = File{"otto-connections.csv", "text/csv;charset=utf-8", csv}
	case "dbeaver_mysql":
		file = File{"dbeaver-mysql.csv", "text/csv;charset=utf-8", csv}
	case "dbeaver_mongodb":
		file = File{"dbeaver-mongodb.csv", "text/csv;charset=utf-8", csv}
	case "nosqlbooster":
		file = File{"nosqlbooster-mongodb.txt", "text/plain;charset=utf-8", uris}
	case "redisinsight":
		file = File{Name: "redisinsight-connections.json", MIME: "application/json"}
		file.Content, e = pretty(native)
	case "mysql_workbench":
		file = File{"connections.xml", "application/xml", workbench + "</value></data>\n"}
	}
	if e != nil {
		return Result{}, e
	}
	r.Files = append(r.Files, file)
	if format == "mysql_workbench" && r.ContainsPasswords {
		credentials := []any{}
		for _, record := range records {
			if pw := get(record, "password"); pw != nil {
				credentials = append(credentials, object("id", get(record, "id"), "name", get(record, "name"), "host", get(get(record, "params"), "host"), "user", get(get(record, "params"), "user"), "password", pw))
			}
		}
		text, e := pretty(object("instructions", "Enter these passwords manually into Workbench Store in Vault; this is not a native credential import.", "connections", credentials))
		if e != nil {
			return Result{}, e
		}
		r.Files = append(r.Files, File{"workbench-credentials.json", "application/json", text})
		r.Warnings = append(r.Warnings, "Workbench cannot import portable vault passwords. The separate credential file contains plaintext passwords for manual entry.")
	}
	if r.ContainsPasswords {
		r.Warnings = append(r.Warnings, "This prepared export contains plaintext credentials. Download only to a trusted location.")
	}
	if format == "json" || format == "csv" {
		r.Warnings = append(r.Warnings, "Local paths and free-form commands are retained as configuration. Referenced SSH/private-key files are not read. Review custom command text before sharing.")
	}
	size := 0
	for _, f := range r.Files {
		size += len(f.Content)
	}
	if size > 32*1024*1024 {
		return Result{}, invalid("Connection export exceeds 32 MiB; select fewer workspaces")
	}
	return r, nil
}

// ExtractPassword is the source URI credential primitive shared by archive
// sanitization. Invalid encoding errors contain no credential-bearing input.
func ExtractPassword(uri string) (string, string, bool, error) { return extractPassword(uri) }
