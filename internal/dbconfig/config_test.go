package dbconfig

import (
	"encoding/json"
	"fmt"
	"otto/internal/connectionsrepo"
	"strings"
	"testing"
)

func parseFixture(t *testing.T, k connectionsrepo.ConnectionKind, p string) ParsedProfile {
	t.Helper()
	secret := "fake password"
	r, e := Parse(connectionsrepo.Connection{Kind: k, Params: json.RawMessage(p)}, &secret)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func TestEngineDefaultsParamsAndSecretPreservation(t *testing.T) {
	for _, tc := range []struct {
		k    connectionsrepo.ConnectionKind
		port uint16
	}{{connectionsrepo.Mysql, 3306}, {connectionsrepo.Redis, 6379}, {connectionsrepo.Mongodb, 27017}, {connectionsrepo.Clickhouse, 8123}, {connectionsrepo.Postgres, 5432}} {
		r := parseFixture(t, tc.k, `{"host":"db.fixture","user":"u","database":"fallback","db":"chosen","__socks_port":444,"__other":"untrusted","timezone":"UTC"}`)
		c := r.Config
		if c.Port != tc.port || string(c.Engine) != string(tc.k) || c.Host != "db.fixture" || c.User == nil || *c.User != "u" || c.Database == nil || *c.Database != "chosen" || c.Password == nil || *c.Password != "fake password" || r.SSH != nil {
			t.Fatal(c)
		}
		for key := range c.Params {
			if strings.HasPrefix(key, "__") {
				t.Fatal("untrusted internal parameter retained")
			}
		}
		if c.ParamString("timezone") == nil || *c.ParamString("timezone") != "UTC" {
			t.Fatal("engine extra lost")
		}
		if strings.Contains(fmt.Sprintf("%+v", c), "fake password") {
			t.Fatal("debug exposed password")
		}
	}
}

// Parse intentionally initializes TLSConfig{Mode: Disabled, Verify: true} so
// default profiles (including ClickHouse 9440) and {"secure":true} never
// silently disable certificate verification (see tls_roundtrip_test.go);
// Go zero-value TLSConfig{Verify: false} remains covered separately by
// TestTLSZeroValueMatchesRustDerivedDefault.
func TestTLSDefaultConstructionDiffersFromSerdeDefaults(t *testing.T) {
	for _, tc := range []struct {
		p      string
		mode   TLSMode
		verify bool
	}{{`{}`, Disabled, true}, {`{"secure":true}`, Required, true}, {`{"tls":{}}`, Disabled, true}, {`{"tls":{"mode":"require"}}`, Required, true}, {`{"tls":{"mode":{"prefer":null},"verify":false}}`, Preferred, false}, {`{"tls":{"mode":"disable"},"secure":true}`, Disabled, true}, {`{"tls":["required",true]}`, Required, true}} {
		c := parseFixture(t, connectionsrepo.Postgres, tc.p).Config
		if c.TLS.Mode != tc.mode || c.TLS.Verify != tc.verify || c.TLS.Enabled() != (tc.mode != Disabled) || c.TLS.Required() != (tc.mode == Required) {
			t.Fatal(tc, c.TLS)
		}
	}
	c := parseFixture(t, connectionsrepo.Mysql, `{"tls":{"mode":"required","client_key":"fake private material","ca_cert":"fakeCA","server_name":"db.fixture"}}`).Config
	if c.TLS.ClientKey == nil || *c.TLS.ClientKey != "fake private material" || strings.Contains(fmt.Sprintf("%+v", c), "fake private material") {
		t.Fatal("TLS material exposed/dropped")
	}
}
func TestPortsAndSSHSerdeTypes(t *testing.T) {
	for _, p := range []string{`{"port":0}`, `{"port":65535}`, `{"port":"+22"}`, `{"port":""}`, `{"port":null}`} {
		parseFixture(t, connectionsrepo.Mysql, p)
	}
	for _, p := range []string{`{"port":-1}`, `{"port":65536}`, `{"port":22.0}`, `{"port":" 22"}`, `{"tls":{"mode":"bogus"}}`, `{"tls":{"verify":null}}`, `{"ssh":{}}`, `{"ssh":{"host":"h","port":"22"}}`, `{"ssh":{"host":"h","user":null}}`} {
		if _, e := Parse(connectionsrepo.Connection{Kind: connectionsrepo.Mysql, Params: json.RawMessage(p)}, nil); e == nil {
			t.Fatal("invalid source config accepted", p)
		}
	}
	r := parseFixture(t, connectionsrepo.Postgres, `{"ssh":{"host":"jump.fixture"}}`)
	if r.SSH == nil || r.SSH.Port != 22 || r.SSH.User != "" {
		t.Fatal(r.SSH)
	}
	r = parseFixture(t, connectionsrepo.Postgres, `{"ssh":["jump.fixture"]}`)
	if r.SSH == nil || r.SSH.Port != 22 {
		t.Fatal(r.SSH)
	}
	// Parsing config does not open/validate the SSH destination; source validates at launch.
	r = parseFixture(t, connectionsrepo.Postgres, `{"ssh":{"host":"-not-valid"}}`)
	if r.SSH == nil {
		t.Fatal("parse changed validation stage")
	}
}
func TestUnsupportedKindsAndNonObjectParams(t *testing.T) {
	for _, k := range []connectionsrepo.ConnectionKind{connectionsrepo.SSH, connectionsrepo.Custom} {
		if _, e := Parse(connectionsrepo.Connection{Kind: k, Params: json.RawMessage(`{}`)}, nil); e == nil {
			t.Fatal(k)
		}
	}
	for _, raw := range []string{`null`, `[]`, `"text"`, `3`} {
		r := parseFixture(t, connectionsrepo.Redis, raw)
		if len(r.Config.Params) != 0 || r.Config.Host != "" {
			t.Fatal(raw, r)
		}
	}
}
func TestProfileValueMaterializesNestedDuplicateFieldsBeforeTypedTLS(t *testing.T) {
	r, e := Parse(connectionsrepo.Connection{Kind: connectionsrepo.Postgres, Params: json.RawMessage(`{"tls":{"verify":false,"verify":true},"extra":{"key":"old","key":"new"}}`)}, nil)
	if e != nil {
		t.Fatal("source serde Value already materialized duplicate keys", e)
	}
	if !r.Config.TLS.Verify || strings.Count(string(r.Config.Params["extra"]), `"key"`) != 1 {
		t.Fatal("nested Value not materialized", r.Config.TLS, string(r.Config.Params["extra"]))
	}
}
func TestTLSZeroValueMatchesRustDerivedDefault(t *testing.T) {
	var c TLSConfig
	if c.Mode != Disabled || c.Verify || c.Enabled() || c.Required() {
		t.Fatal("Go zero value differs from Rust TlsConfig::default", c)
	}
}
func TestTLSConfigSourceSerdeRoundTrip(t *testing.T) {
	var c TLSConfig
	if e := json.Unmarshal([]byte(`{}`), &c); e != nil || !c.Verify || c.Mode != Disabled {
		t.Fatal("explicit serde defaults", c, e)
	}
	for _, raw := range []string{`"disable"`, `{"require":null}`} {
		var mode TLSMode
		if e := json.Unmarshal([]byte(raw), &mode); e != nil {
			t.Fatal(e)
		}
	}
	b, e := json.Marshal(TLSConfig{})
	if e != nil || !strings.Contains(string(b), `"mode":"disabled"`) {
		t.Fatal("canonical serialized mode", string(b), e)
	}
}
