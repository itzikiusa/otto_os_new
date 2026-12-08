package mysql

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	dbformat "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/format"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/tlsroots"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
)

func mysqlSessionTZ(c model.Config) string {
	v := c.ParamString("timezone")
	if v == nil || strings.EqualFold(*v, "UTC") {
		return "+00:00"
	}
	return *v
}
func connectSetupSQL(tz string) string {
	return "SET time_zone = '" + strings.ReplaceAll(tz, "'", "''") + "', SESSION information_schema_stats_expiry = 86400"
}
func connectSetupFallbackSQL(tz string) []string {
	return []string{"SET time_zone = '" + strings.ReplaceAll(tz, "'", "''") + "'", "SET SESSION information_schema_stats_expiry = 86400"}
}
func useDBSQL(db string) string { return "USE `" + strings.ReplaceAll(db, "`", "``") + "`" }
func sessionSetupSQL(db *string) string {
	if db != nil && *db != "" {
		return useDBSQL(*db) + "; SELECT CONNECTION_ID(), DATABASE()"
	}
	return "SELECT CONNECTION_ID(), DATABASE()"
}
func invalid(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
func upstream(e error) error {
	var db *native.MySQLError
	if errors.As(e, &db) {
		var state *string
		if db.SQLState != ([5]byte{}) {
			s := string(db.SQLState[:])
			state = &s
		}
		return core.Error{Kind: core.Upstream, Detail: dbformat.MySQLMessage(db.Message, db.Number, state)}
	}
	var ce core.Error
	if errors.As(e, &ce) {
		return e
	}
	return core.Error{Kind: core.Upstream, Detail: e.Error()}
}
func nativeScopeError(reason string) error {
	return core.Error{Kind: core.Forbidden, Detail: "native_scope_required: " + reason + "; configure an administrator-provisioned restricted credential profile"}
}
func parseNativeGrants(rows []string) ([]model.NativeGrant, error) {
	if len(rows) == 0 {
		return nil, nativeScopeError("native privilege inspection returned no grants")
	}
	out := []model.NativeGrant{}
	for _, row := range rows {
		s, ok := strings.CutPrefix(row, "GRANT ")
		if !ok {
			return nil, nativeScopeError("native roles or unrecognized grant format are unsupported")
		}
		priv, target, ok := strings.Cut(s, " ON ")
		if !ok {
			return nil, nativeScopeError("native roles or unrecognized grant format are unsupported")
		}
		scope, principal, ok := strings.Cut(target, " TO ")
		if !ok {
			return nil, nativeScopeError("unrecognized native grant target")
		}
		if strings.Contains(principal, "WITH GRANT OPTION") {
			return nil, nativeScopeError("native credential has grant authority")
		}
		if priv == "USAGE" && scope == "*.*" {
			continue
		}
		child, ok := strings.CutPrefix(scope, "`")
		if ok {
			child, ok = strings.CutSuffix(child, "`.*")
		}
		valid := ok && child != ""
		for _, r := range child {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				valid = false
			}
		}
		if !valid {
			return nil, nativeScopeError("only exact simple database-level native grants are supported (no wildcard/global/table grants)")
		}
		for _, p := range strings.Split(priv, ", ") {
			op := ""
			switch p {
			case "SELECT":
				op = "db_query"
			case "INSERT", "UPDATE", "DELETE":
				op = "db_data"
			case "CREATE", "ALTER", "DROP", "INDEX", "REFERENCES", "TRIGGER":
				op = "db_schema"
			case "SHOW VIEW":
				op = "db_browse"
			default:
				return nil, nativeScopeError("native credential has unsupported administrative, routine, or session privileges")
			}
			g := model.NativeGrant{Child: child, Operation: op}
			found := false
			for _, v := range out {
				if v == g {
					found = true
					break
				}
			}
			if !found {
				out = append(out, g)
			}
		}
	}
	return out, nil
}
func buildClientConfig(c model.Config) (*native.Config, error) {
	o := native.NewConfig()
	o.User = "root"
	if c.User != nil && *c.User != "" {
		o.User = *c.User
	}
	if c.Password != nil {
		o.Passwd = *c.Password
	}
	if c.Database != nil && *c.Database != "" {
		o.DBName = *c.Database
	}
	o.Net = "tcp"
	o.Addr = net.JoinHostPort(c.Host, strconv.Itoa(int(c.Port)))
	o.ClientFoundRows = true
	o.InterpolateParams = true
	o.MultiStatements = true
	o.ParseTime = false
	if c.TLS.Enabled() {
		var extra []byte
		verify := c.TLS.Mode == model.TLSRequired && c.TLS.Verify
		if verify && c.TLS.CACert != nil {
			extra = []byte(*c.TLS.CACert)
		}
		roots, e := tlsroots.Pool(extra)
		if e != nil {
			return nil, e
		}
		checkable := c.ParamString("__tunnel_host") == nil && (c.TLS.ServerName == nil || *c.TLS.ServerName == "")
		t := &tls.Config{RootCAs: roots, ServerName: c.Host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: !verify || !checkable}
		if verify && !checkable {
			t.VerifyConnection = tlsroots.ChainVerifier(roots)
		}
		hasCert := c.TLS.ClientCert != nil && *c.TLS.ClientCert != ""
		hasKey := c.TLS.ClientKey != nil && *c.TLS.ClientKey != ""
		if hasCert != hasKey {
			return nil, invalid("user auth key and certs must be given together")
		}
		if hasCert && hasKey {
			cert, e := tls.X509KeyPair([]byte(*c.TLS.ClientCert), []byte(*c.TLS.ClientKey))
			if e != nil {
				return nil, invalid("invalid TLS client certificate/key")
			}
			t.Certificates = []tls.Certificate{cert}
		}
		o.TLS = t
		o.AllowFallbackToPlaintext = c.TLS.Mode == model.TLSPreferred
	}
	return o, nil
}

// decodeCell selects by native column metadata, never by JSON-looking text.
func decodeCell(typ string, raw any) any {
	if raw == nil {
		return nil
	}
	if t, ok := raw.(time.Time); ok {
		return t.Format("2006-01-02 15:04:05.999999999")
	}
	var b []byte
	switch v := raw.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	case int64:
		return model.I64ToJSON(v)
	case uint64:
		return model.U64ToJSON(v)
	case float32:
		f := float64(v)
		return sqlutil.FloatToJSON(&f)
	case float64:
		return sqlutil.FloatToJSON(&v)
	case bool:
		return v
	default:
		return fmt.Sprint(v)
	}
	text := string(b)
	switch typ {
	case "BOOLEAN", "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "BIGINT":
		if n, e := strconv.ParseInt(text, 10, 64); e == nil {
			return model.I64ToJSON(n)
		}
	case "TINYINT UNSIGNED", "SMALLINT UNSIGNED", "MEDIUMINT UNSIGNED", "INT UNSIGNED", "BIGINT UNSIGNED":
		if n, e := strconv.ParseUint(text, 10, 64); e == nil {
			return model.U64ToJSON(n)
		}
	case "FLOAT", "DOUBLE":
		if n, e := strconv.ParseFloat(text, 64); e == nil {
			return sqlutil.FloatToJSON(&n)
		}
	case "DECIMAL":
		return text
	case "JSON":
		if _, e := serdejson.ParseValue(b); e == nil {
			d := json.NewDecoder(bytes.NewReader(b))
			d.UseNumber()
			var v any
			if d.Decode(&v) == nil {
				return v
			}
		}
	case "DATE":
		if t, e := time.Parse("2006-01-02", text); e == nil {
			return t.Format("2006-01-02")
		}
	case "DATETIME", "TIMESTAMP":
		if t, e := time.Parse("2006-01-02 15:04:05.999999999", text); e == nil {
			return chronoDateTime(t)
		}
	case "TIME":
		if t, e := time.Parse("15:04:05.999999999", text); e == nil {
			return chronoTime(t)
		}
		return text
	case "BINARY", "VARBINARY", "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB", "GEOMETRY":
		return base64.StdEncoding.EncodeToString(b)
	}
	if utf8.Valid(b) {
		return text
	}
	return base64.StdEncoding.EncodeToString(b)
}
func chronoDateTime(t time.Time) string { return t.Format("2006-01-02 ") + chronoTime(t) }
func chronoTime(t time.Time) string {
	s := t.Format("15:04:05")
	n := t.Nanosecond()
	if n == 0 {
		return s
	}
	digits := 9
	if n%1000000 == 0 {
		digits = 3
	} else if n%1000 == 0 {
		digits = 6
	}
	return s + "." + fmt.Sprintf("%09d", n)[:digits]
}

func sourceTypeName(native string) string {
	if name, ok := strings.CutPrefix(native, "UNSIGNED "); ok {
		return name + " UNSIGNED"
	}
	return native
}

// Native stream errors in source batch entries use SQLx's Display form;
// single-request upstream errors use the structured trailer above.
func nativeErrorText(e error) string {
	var db *native.MySQLError
	if errors.As(e, &db) {
		if db.SQLState != ([5]byte{}) {
			return fmt.Sprintf("error returned from database: %d (%s): %s", db.Number, db.SQLState[:], db.Message)
		}
		return fmt.Sprintf("error returned from database: %d: %s", db.Number, db.Message)
	}
	return e.Error()
}
