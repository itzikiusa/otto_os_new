package mysql

import (
	"encoding/json"
	"errors"
	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	dbformat "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/format"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestSourceMySQLTypedCellsKeepNativeTypes(t *testing.T) {
	cases := []struct {
		typ       string
		raw, want any
	}{{"VARCHAR", []byte("null"), "null"}, {"TEXT", []byte("123"), "123"}, {"VARCHAR", []byte("true"), "true"}, {"VARCHAR", []byte("123456789012345678901234567890"), "123456789012345678901234567890"}, {"JSON", []byte(`{"x":null,"n":9007199254740993}`), map[string]any{"x": nil, "n": json.Number("9007199254740993")}}, {"BIGINT", []byte("9007199254740992"), "9007199254740992"}, {"BIGINT UNSIGNED", []byte("18446744073709551615"), "18446744073709551615"}, {"INT", []byte("42"), int64(42)}, {"DECIMAL", []byte("123456789012345678901.2300"), "123456789012345678901.2300"}, {"BLOB", []byte{0, 1, 2}, "AAEC"}, {"VARCHAR", []byte{255}, "/w=="}, {"DATE", []byte("2026-01-02"), "2026-01-02"}, {"DATETIME", []byte("2026-01-02 03:04:05.120000"), "2026-01-02 03:04:05.120"}, {"TIME", []byte("125:00:01"), "125:00:01"}, {"INT", nil, nil}, {"DOUBLE", math.Inf(1), "Infinity"}}
	for _, tc := range cases {
		if got := decodeCell(tc.typ, tc.raw); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s raw=%v got=%#v want=%#v", tc.typ, tc.raw, got, tc.want)
		}
	}
}
func TestSourceMySQLSessionSQL(t *testing.T) {
	c := model.FromConfig(dbconfig.ResolvedConfig{})
	if mysqlSessionTZ(c) != "+00:00" {
		t.Fatal(mysqlSessionTZ(c))
	}
	c.Params = map[string]json.RawMessage{"timezone": json.RawMessage(`"utc"`)}
	if mysqlSessionTZ(c) != "+00:00" {
		t.Fatal("UTC normalization")
	}
	if connectSetupSQL("Etc/'quoted") != "SET time_zone = 'Etc/''quoted', SESSION information_schema_stats_expiry = 86400" {
		t.Fatal("setup escaping")
	}
	if useDBSQL("db`x") != "USE `db``x`" {
		t.Fatal("identifier escaping")
	}
	db := "shop"
	if sessionSetupSQL(&db) != "USE `shop`; SELECT CONNECTION_ID(), DATABASE()" || sessionSetupSQL(nil) != "SELECT CONNECTION_ID(), DATABASE()" {
		t.Fatal("source one-roundtrip scope")
	}
	if got := connectSetupFallbackSQL("+03:00"); len(got) != 2 || got[1] != "SET SESSION information_schema_stats_expiry = 86400" {
		t.Fatal(got)
	}
}
func TestSourceNativeGrantCeilingParsing(t *testing.T) {
	rows := []string{"GRANT USAGE ON *.* TO `u`@`%`", "GRANT SELECT, INSERT, SHOW VIEW ON `shop`.* TO `u`@`%`"}
	g, e := parseNativeGrants(rows)
	if e != nil || len(g) != 3 {
		t.Fatal(g, e)
	}
	for _, s := range []string{"GRANT ALL PRIVILEGES ON *.* TO `u`@`%`", "GRANT SELECT ON `shop%`.* TO `u`@`%`", "GRANT SELECT ON `shop`.* TO `u`@`%` WITH GRANT OPTION", "GRANT EXECUTE ON `shop`.* TO `u`@`%`", "GRANT `reader`@`%` TO `u`@`%`"} {
		if _, e := parseNativeGrants([]string{s}); e == nil {
			t.Fatal("unsafe native ceiling", s)
		}
	}
}
func TestSourceMySQLClientOptions(t *testing.T) {
	c := model.FromConfig(dbconfig.ResolvedConfig{Host: "::1", Port: 3306})
	o, e := buildClientConfig(c)
	if e != nil || o.User != "root" || o.Addr != "[::1]:3306" || !o.ClientFoundRows || !o.MultiStatements || o.AllowAllFiles || o.AllowCleartextPasswords || o.ParseTime || o.TLS != nil {
		t.Fatal("native defaults differ", e)
	}
	for _, tc := range []struct {
		mode                                     dbconfig.TLSMode
		verify, tunnel, override, skip, fallback bool
	}{{dbconfig.Required, true, false, false, false, false}, {dbconfig.Required, true, true, false, true, false}, {dbconfig.Required, true, false, true, true, false}, {dbconfig.Required, false, false, false, true, false}, {dbconfig.Preferred, true, false, false, true, true}} {
		c.TLS = dbconfig.TLSConfig{Mode: tc.mode, Verify: tc.verify}
		c.Params = map[string]json.RawMessage{}
		if tc.tunnel {
			c.Params["__tunnel_host"] = json.RawMessage(`"db.fixture"`)
		}
		if tc.override {
			s := "ignored-source-override"
			c.TLS.ServerName = &s
		}
		o, e = buildClientConfig(c)
		if e != nil || o.TLS == nil || o.TLS.InsecureSkipVerify != tc.skip || o.AllowFallbackToPlaintext != tc.fallback {
			t.Fatal(tc, e)
		}
		if tc.verify && (tc.tunnel || tc.override) && o.TLS.VerifyConnection == nil {
			t.Fatal("chain-only became no verification")
		}
	}
	_ = time.Second
}

func TestSourceSQLxTLSMaterialBranches(t *testing.T) {
	empty, bad := "", "not a certificate"
	for _, tc := range []struct {
		name          string
		mode          model.TLSMode
		verify        bool
		cert, key, ca *string
		wantErr       bool
	}{
		{"half-client-cert", model.TLSRequired, true, &bad, nil, nil, true},
		{"half-client-key", model.TLSRequired, false, nil, &bad, nil, true},
		{"empty-pair-is-absent", model.TLSRequired, true, &empty, &empty, nil, false},
		{"unverified-ignores-ca", model.TLSRequired, false, nil, nil, &bad, false},
		{"preferred-ignores-ca", model.TLSPreferred, true, nil, nil, &bad, false},
		{"verified-non-pem-adds-no-roots", model.TLSRequired, true, nil, nil, &bad, false},
		{"disabled-ignores-auth-material", model.TLSDisabled, true, &bad, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := model.FromConfig(dbconfig.ResolvedConfig{Host: "db.fixture", Port: 3306, TLS: dbconfig.TLSConfig{Mode: tc.mode, Verify: tc.verify, ClientCert: tc.cert, ClientKey: tc.key, CACert: tc.ca}})
			_, e := buildClientConfig(c)
			if (e != nil) != tc.wantErr {
				t.Fatalf("sourceTLSmaterial branch error=%v wantErr=%t", e, tc.wantErr)
			}
		})
	}
}

func TestNativeFloat32AndUnsignedMetadataMatchSQLxShapes(t *testing.T) {
	if v := decodeCell("FLOAT", float32(1.25)); v != float64(1.25) {
		t.Fatalf("native FLOAT became %T %v", v, v)
	}
	for _, name := range []string{"TINYINT", "SMALLINT", "MEDIUMINT", "INT", "BIGINT"} {
		if got := sourceTypeName("UNSIGNED " + name); got != name+" UNSIGNED" {
			t.Fatal("native type metadata differs from source", got)
		}
	}
}

func TestNativeMySQLErrorUsesSourceStructuredTrailer(t *testing.T) {
	state := [5]byte{'4', '2', 'S', '0', '2'}
	e := upstream(&native.MySQLError{Number: 1146, SQLState: state, Message: "Table 'shop.missing' doesn't exist"})
	var got core.Error
	if !errors.As(e, &got) {
		t.Fatal(e)
	}
	s := string(state[:])
	want := dbformat.MySQLMessage("Table 'shop.missing' doesn't exist", 1146, &s)
	if got.Detail != want {
		t.Fatalf("native error lost source structured metadata: %q want%q", got.Detail, want)
	}
}
