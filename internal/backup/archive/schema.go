package archive

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"math"
	"sort"
	"strings"

	"errors"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"otto/internal/backup/archivefs"
	"otto/internal/backup/connectionexport"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"unicode/utf8"
)

const MaxArchiveBytes = 256 * 1024 * 1024
const MaxFileBytes = 64 * 1024 * 1024

type Row = map[string]any
type ColumnSpec struct {
	Name     string
	Nullable bool
	PK       int64
}
type TableSpec struct {
	Columns     []ColumnSpec
	UserColumns []string
}
type SQL interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func invalid(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
func dbError(e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: "Archive database: " + e.Error()}
}
func set(values ...string) map[string]bool {
	o := map[string]bool{}
	for _, v := range values {
		o[v] = true
	}
	return o
}
func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func InspectSchema(ctx context.Context, c SQL) (map[string]TableSpec, error) {
	rows, e := c.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE '_sqlx_%' ORDER BY name")
	if e != nil {
		return nil, dbError(e)
	}
	names := []string{}
	for rows.Next() {
		var n string
		if e = rows.Scan(&n); e != nil {
			rows.Close()
			return nil, dbError(e)
		}
		names = append(names, n)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, dbError(e)
	}
	out := map[string]TableSpec{}
	for _, n := range names {
		cols, e := c.QueryContext(ctx, "PRAGMA table_info("+quote(n)+")")
		if e != nil {
			return nil, dbError(e)
		}
		spec := TableSpec{Columns: []ColumnSpec{}, UserColumns: []string{}}
		for cols.Next() {
			var cid, notnull, pk int64
			var name, typ string
			var def any
			if e = cols.Scan(&cid, &name, &typ, &notnull, &def, &pk); e != nil {
				cols.Close()
				return nil, dbError(e)
			}
			spec.Columns = append(spec.Columns, ColumnSpec{name, notnull == 0, pk})
		}
		e = cols.Err()
		cols.Close()
		if e != nil {
			return nil, dbError(e)
		}
		fk, e := c.QueryContext(ctx, "PRAGMA foreign_key_list("+quote(n)+")")
		if e != nil {
			return nil, dbError(e)
		}
		for fk.Next() {
			var id, seq int64
			var table, from, to, onupdate, ondelete, match string
			if e = fk.Scan(&id, &seq, &table, &from, &to, &onupdate, &ondelete, &match); e != nil {
				fk.Close()
				return nil, dbError(e)
			}
			if table == "users" {
				spec.UserColumns = append(spec.UserColumns, from)
			}
		}
		e = fk.Err()
		fk.Close()
		if e != nil {
			return nil, dbError(e)
		}
		out[n] = spec
	}
	return out, nil
}
func ExcludedTable(name string, portable bool) bool {
	return strings.HasPrefix(name, "sqlite_") || strings.HasPrefix(name, "_sqlx_") || strings.Contains(name, "_fts") || excludedTables[name] || portable && !portableTables[name]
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
func SecretKey(k string) bool {
	k = strings.ReplaceAll(asciiLower(k), "-", "_")
	if safeSecretNames[k] {
		return false
	}
	for _, part := range []string{"password", "passwd", "secret", "token", "api_key", "apikey", "access_key", "private_key", "credential", "keychain", "keyref", "auth_token"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return k == "authorization" || k == "cookie" || k == "set-cookie" || k == "password_hash" || k == "otp_hash" || k == "token_hash" || k == "bot_token_ref" || k == "app_token_ref"
}
func get(v any, k string) any {
	if o, ok := v.(*orderedjson.Object); ok {
		x, _ := o.Get(k)
		return x
	}
	return nil
}
func text(v any) string    { s, _ := v.(string); return s }
func compact(v any) string { b, _ := orderedjson.Marshal(v); return string(b) }
func filteredQuery(u *whatwg.Url) {
	pairs := [][2]string{}
	u.SearchParams().Iterate(func(p *whatwg.NameValuePair) {
		if !SecretKey(p.Name) {
			pairs = append(pairs, [2]string{p.Name, p.Value})
		}
	})
	u.SetSearch("")
	for _, p := range pairs {
		u.SearchParams().Append(p[0], p[1])
	}
}
func scrubString(s string) string {
	if strings.HasPrefix(s, "keychain:") || strings.HasPrefix(s, "secret:") || strings.HasPrefix(s, "otto-keychain:") {
		return ""
	}
	normalized := s
	t, _, found, e := connectionexport.ExtractPassword(s)
	if e != nil {
		return "[invalid credential URI removed]"
	}
	if found {
		normalized = strings.ReplaceAll(t, "{secret}", "")
	}
	if u, e := whatwg.Parse(normalized); e == nil {
		switch u.Protocol() {
		case "http:", "https:", "mongodb:", "mongodb+srv:", "redis:", "rediss:", "mysql:", "postgres:", "postgresql:", "clickhouse:", "ssh:":
			u.SetPassword("")
			filteredQuery(u)
			return u.Href(false)
		}
	}
	if base, q, ok := strings.Cut(normalized, "?"); ok && strings.Contains(base, "://") {
		u, _ := whatwg.Parse("https://archive.invalid/")
		u.SetSearch(q)
		filteredQuery(u)
		query := strings.TrimPrefix(u.Search(), "?")
		if query == "" {
			return base
		}
		return base + "?" + query
	}
	if strings.Contains(normalized, "-----BEGIN") || strings.HasPrefix(asciiLower(normalized), "bearer ") || strings.HasPrefix(asciiLower(normalized), "basic ") {
		return ""
	}
	return normalized
}
func secretMembers(kind string) []string {
	switch kind {
	case "bearer":
		return []string{"token"}
	case "basic":
		return []string{"password"}
	case "api_key":
		return []string{"value"}
	case "oauth2":
		return []string{"client_secret", "refresh_token", "password", "access_token"}
	}
	return nil
}
func hasCredentials(v any) bool {
	switch x := v.(type) {
	case *orderedjson.Object:
		for _, k := range secretMembers(text(get(x, "type"))) {
			if _, ok := x.Get(k); ok {
				return true
			}
		}
		found := false
		x.Range(func(k string, v any) bool { found = SecretKey(k) || k == "$secret" || hasCredentials(v); return !found })
		return found || SecretKey(text(get(x, "key"))) || SecretKey(text(get(x, "name")))
	case []any:
		for _, v := range x {
			if hasCredentials(v) {
				return true
			}
		}
	case string:
		if strings.HasPrefix(x, "keychain:") || strings.HasPrefix(x, "secret:") || strings.HasPrefix(x, "otto-keychain:") || strings.Contains(x, "-----BEGIN") || strings.HasPrefix(asciiLower(x), "bearer ") || strings.HasPrefix(asciiLower(x), "basic ") {
			return true
		}
		if _, _, found, e := connectionexport.ExtractPassword(x); e == nil && found {
			return true
		}
		if u, e := whatwg.Parse(x); e == nil {
			found := false
			u.SearchParams().Iterate(func(p *whatwg.NameValuePair) { found = found || SecretKey(p.Name) })
			if found {
				return true
			}
		}
		if v, e := orderedjson.Decode([]byte(x)); e == nil {
			if _, isString := v.(string); !isString {
				return hasCredentials(v)
			}
		}
	}
	return false
}
func ScrubJSON(v any) any {
	switch x := orderedjson.Clone(v).(type) {
	case *orderedjson.Object:
		for _, k := range secretMembers(text(get(x, "type"))) {
			x.Remove(k)
		}
		if _, ok := x.Get("$secret"); ok {
			return orderedjson.New()
		}
		if SecretKey(text(get(x, "key"))) || SecretKey(text(get(x, "name"))) {
			x.Set("value", "")
		}
		keys := []string{}
		x.Range(func(k string, _ any) bool {
			if SecretKey(k) {
				keys = append(keys, k)
			}
			return true
		})
		for _, k := range keys {
			x.Remove(k)
		}
		x.Range(func(k string, v any) bool { x.Set(k, ScrubJSON(v)); return true })
		return x
	case []any:
		for i, v := range x {
			x[i] = ScrubJSON(v)
		}
		return x
	case string:
		return scrubString(x)
	default:
		return x
	}
}
func truthy(r Row, k string) bool {
	switch n := r[k].(type) {
	case bool:
		return n
	case int64:
		return n != 0
	case json.Number:
		i, e := n.Int64()
		return e == nil && i != 0
	}
	return false
}
func Inert(table string, r Row) {
	if table == "session_native_notices" {
		// Preserve original opaque identity/order, never import an active
		// delivery attempt or reconstruct historical work as a new notice.
		r["state"] = "historical"
	}
	if table == "session_agent_state" {
		// This is a cloned archive row, not the source database. A restored
		// connection never inherits a live writer epoch, pending input, or process.
		epoch, err := json.Number(compact(r["epoch"])).Int64()
		if err != nil || epoch < 0 || epoch == math.MaxInt64 {
			r["epoch"] = int64(math.MaxInt64)
		} else {
			r["epoch"] = epoch + 1
		}
		r["phase"] = "disconnected"
		r["active_turn_id"] = ""
		r["delivery_unknown"] = int64(0)
	}
	if table == "users" {
		r["password_hash"] = ""
		r["disabled"] = int64(1)
		r["is_root"] = int64(0)
	}
	if set("scheduled_tasks", "mcp_auto_approve_rules", "personal_agents", "personal_agent_schedules", "workflow_triggers", "swarm_channel_triggers", "mcp_servers", "plugins", "workspace_integrations", "broker_lag_alerts", "k8s_monitor_configs")[table] {
		if _, ok := r["enabled"]; ok {
			r["enabled"] = int64(0)
		}
	}
	if table == "sessions" {
		r["status"] = "exited"
		r["provider_session_id"] = nil
	}
	if table == "goal_loops" && r["status"] == "running" || (table == "swarms" || table == "swarm_agents") && r["status"] == "active" {
		r["status"] = "paused"
	}
	if set("workflow_runs", "otto_runs", "swarm_runs", "scheduled_task_runs", "personal_agent_runs", "skill_evals", "skill_reviews", "product_analyses", "product_analysis_agents", "product_discovery_runs", "goal_loop_iterations", "improvement_runs")[table] && set("pending", "queued", "running", "executing", "waiting", "waiting_approval", "planning", "evaluating", "digesting")[text(r["status"])] {
		status := "error"
		if table == "otto_runs" || table == "improvement_runs" {
			status = "failed"
		}
		r["status"] = status
	}
	if table == "mcp_approvals" || table == "work_approvals" {
		r["status"] = "expired"
	}
	if table == "api_automation_runs" && r["status"] == "running" {
		r["status"] = "interrupted"
		if v, e := orderedjson.Decode([]byte(text(r["record_json"]))); e == nil {
			if o, ok := v.(*orderedjson.Object); ok {
				o.Set("status", "interrupted")
				o.Set("error", "Imported history; execution was not resumed.")
				r["record_json"] = compact(o)
			}
		}
	}
	if table == "vaults" {
		r["scan_state"] = "idle"
		r["last_scan_at"] = nil
	}
}
func stringList(v any) []string {
	var out []string
	if json.Unmarshal([]byte(text(v)), &out) != nil {
		return nil
	}
	return out
}
func Sanitize(table string, spec TableSpec, r Row, reconnect map[string]bool) {
	id := ""
	if v, ok := r["id"]; ok {
		id = compact(v)
	}
	env := stringList(r["secret_keys_json"])
	mcpEnv := stringList(r["secret_env_keys"])
	mcpHeaders := stringList(r["secret_header_keys"])
	dirty := len(env)+len(mcpEnv)+len(mcpHeaders) > 0
	for _, v := range r {
		dirty = dirty || hasCredentials(v)
	}
	if dirty {
		reconnect[table+"/"+id+": review and reconnect saved credentials"] = true
	}
	for _, c := range spec.Columns {
		v, ok := r[c.Name]
		if !ok {
			continue
		}
		if SecretKey(c.Name) {
			if v != nil && v != "" {
				reconnect[table+"/"+id+": reconnect credentials"] = true
			}
			if c.Nullable {
				r[c.Name] = nil
			} else {
				r[c.Name] = ""
			}
			continue
		}
		s, ok := v.(string)
		if !ok {
			continue
		}
		if set("url", "uri", "remote_url", "api_base_url", "url_match")[c.Name] {
			s = scrubString(s)
			r[c.Name] = s
		}
		if document, e := orderedjson.Decode([]byte(s)); e == nil {
			if o, ok := document.(*orderedjson.Object); ok {
				if c.Name == "variables_json" {
					for _, key := range env {
						o.Remove(key)
					}
				}
				var keys []string
				if c.Name == "env_json" {
					keys = mcpEnv
				} else if c.Name == "headers_json" {
					keys = mcpHeaders
				}
				kept := orderedjson.New()
				o.Range(func(key string, v any) bool {
					remove := false
					for _, k := range keys {
						remove = remove || asciiLower(k) == asciiLower(key)
					}
					if !remove {
						kept.Set(key, v)
					}
					return true
				})
				document = kept
			}
			if configTables[table] {
				r[c.Name] = compact(ScrubJSON(document))
			}
		}
	}
	if secretTables[table] {
		for k, v := range r {
			if !set("config", "config_json", "uri", "url", "headers_json", "auth_json", "value", "env_json", "kubeconfig_yaml", "params_json", "value_json", "api_base_url", "remote_url")[k] {
				continue
			}
			if s, ok := v.(string); ok {
				if document, e := orderedjson.Decode([]byte(s)); e == nil {
					r[k] = compact(ScrubJSON(document))
				} else if document, e := yamlValue(s); e == nil && isContainer(document) {
					encoded, e := yamlBytes(ScrubJSON(document))
					if e != nil {
						encoded = ""
					}
					r[k] = encoded
				} else {
					r[k] = redact.RedactText(scrubString(s)).Value
				}
			}
		}
	}
	Inert(table, r)
}
func ReadRows(ctx context.Context, c SQL, table string) ([]Row, error) {
	info, e := c.QueryContext(ctx, "PRAGMA table_info("+quote(table)+")")
	if e != nil {
		return nil, dbError(e)
	}
	cols := []ColumnSpec{}
	for info.Next() {
		var cid, notnull, pk int64
		var name, typ string
		var def any
		if e = info.Scan(&cid, &name, &typ, &notnull, &def, &pk); e != nil {
			info.Close()
			return nil, dbError(e)
		}
		cols = append(cols, ColumnSpec{name, notnull == 0, pk})
	}
	e = info.Err()
	info.Close()
	if e != nil {
		return nil, dbError(e)
	}
	// SQLx reads SQLite's runtime storage class. database/sql's driver instead
	// converts declared BOOLEAN/DATETIME columns, losing their original scalar
	// kind/text. Expressions remove those declaration conversions, while typeof
	// distinguishes text bytes from blobs without a lossy text round-trip.
	expressions := []string{}
	for _, col := range cols {
		q := quote(col.Name)
		expressions = append(expressions, "typeof("+q+")", "CASE WHEN typeof("+q+") IN ('text','blob') THEN CAST("+q+" AS BLOB) ELSE "+q+" END")
	}
	ordered := append([]ColumnSpec{}, cols...)
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i].PK, ordered[j].PK
		if a == 0 {
			a = math.MaxInt64
		}
		if b == 0 {
			b = math.MaxInt64
		}
		return a < b
	})
	order := []string{}
	for _, col := range ordered {
		order = append(order, quote(col.Name))
	}
	// Native item row order is its current durable display timeline. The
	// generic composite-PK order would reverse/interleave messages on restore;
	// restore consumes each record slice in order, preserving this exact order.
	if table == "session_native_items" {
		order = []string{"rowid"}
	}
	query := "SELECT " + strings.Join(expressions, ",") + " FROM " + quote(table) + " ORDER BY " + strings.Join(order, ",")
	rows, e := c.QueryContext(ctx, query)
	if e != nil {
		return nil, dbError(e)
	}
	defer rows.Close()
	out := []Row{}
	size := 0
	for rows.Next() {
		values := make([]any, len(cols)*2)
		ptrs := make([]any, len(values))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if e = rows.Scan(ptrs...); e != nil {
			return nil, dbError(e)
		}
		r := Row{}
		for i, col := range cols {
			kind, _ := values[i*2].(string)
			v := values[i*2+1]
			switch kind {
			case "null":
				v = nil
			case "text":
				b, ok := v.([]byte)
				if !ok {
					return nil, dbError(errors.New("invalid SQLite text storage value"))
				}
				if !utf8.Valid(b) {
					return nil, dbError(errors.New("invalid UTF-8 in archive text column"))
				}
				v = string(b)
			case "blob":
				b, ok := v.([]byte)
				if !ok {
					return nil, dbError(errors.New("invalid SQLite blob storage value"))
				}
				v = map[string]any{"$base64": base64.StdEncoding.EncodeToString(b)}
			case "real":
				if n, ok := v.(float64); ok && (math.IsNaN(n) || math.IsInf(n, 0)) {
					v = nil
				}
			}
			r[col.Name] = v
		}
		raw, e := orderedjson.Marshal(r)
		if e != nil {
			return nil, invalid(e.Error())
		}
		size += len(raw)
		if size > MaxArchiveBytes {
			return nil, invalid("Saved records exceed archive size limit")
		}
		out = append(out, r)
	}
	return out, dbError(rows.Err())
}

func InsertRow(ctx context.Context, c SQL, table string, spec TableSpec, r Row) (bool, error) {
	names := []string{}
	for k := range r {
		found := false
		for _, c := range spec.Columns {
			found = found || c.Name == k
		}
		if !found {
			return false, invalid("Unknown or empty columns in " + table)
		}
		names = append(names, k)
	}
	if len(names) == 0 {
		return false, invalid("Unknown or empty columns in " + table)
	}
	sort.Strings(names)
	quoted := []string{}
	args := []any{}
	for _, k := range names {
		quoted = append(quoted, quote(k))
		v := r[k]
		switch x := v.(type) {
		case nil, string, int64, float64:
			args = append(args, x)
		case bool:
			if x {
				args = append(args, int64(1))
			} else {
				args = append(args, int64(0))
			}
		case json.Number:
			if n, e := x.Int64(); e == nil {
				args = append(args, n)
			} else if n, e := x.Float64(); e == nil {
				args = append(args, n)
			} else {
				return false, invalid("Unsupported archive number")
			}
		case map[string]any:
			if _, hasBlob := x["$base64"]; len(x) != 1 || !hasBlob {
				return false, invalid("Archive rows must contain scalar database values")
			}
			raw, ok := x["$base64"].(string)
			if !ok {
				return false, invalid("Invalid database blob")
			}
			b, e := archivefs.DecodeBase64(raw)
			if e != nil {
				return false, invalid("Invalid database blob")
			}
			args = append(args, b)
		case *orderedjson.Object:
			if _, hasBlob := x.Get("$base64"); x.Len() != 1 || !hasBlob {
				return false, invalid("Archive rows must contain scalar database values")
			}
			raw, ok := get(x, "$base64").(string)
			if !ok {
				return false, invalid("Invalid database blob")
			}
			b, e := archivefs.DecodeBase64(raw)
			if e != nil {
				return false, invalid("Invalid database blob")
			}
			args = append(args, b)
		default:
			return false, invalid("Archive rows must contain scalar database values")
		}
	}
	q := "INSERT INTO " + quote(table) + " (" + strings.Join(quoted, ",") + ") VALUES (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ") ON CONFLICT DO NOTHING"
	res, e := c.ExecContext(ctx, q, args...)
	if e != nil {
		return false, dbError(e)
	}
	n, e := res.RowsAffected()
	return n == 1, dbError(e)
}

func isContainer(v any) bool {
	switch v.(type) {
	case *orderedjson.Object, []any:
		return true
	}
	return false
}
