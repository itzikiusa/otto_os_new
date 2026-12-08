package connectionimport

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestSourcePortStringSaturationDiffersFromNumericRangeCheck(t *testing.T) {
	for _, c := range []struct {
		v    any
		want *uint16
	}{{json.Number("65536"), nil}, {"65536", ptr16(65535)}, {json.Number("-1"), ptr16(0)}, {"-1", ptr16(0)}, {"NaN", ptr16(0)}, {"+Inf", ptr16(65535)}, {float64(65535.99), ptr16(65535)}, {float64(65536), nil}, {"1e999", ptr16(65535)}, {"+", nil}} {
		p := JSONPort(c.v)
		if c.want == nil {
			if p != nil {
				t.Fatal(c.v, *p)
			}
		} else {
			portIs(t, p, *c.want)
		}
	}
}

func TestSourceDBeaverFallbackAndUnsupportedProfilesRemainVisible(t *testing.T) {
	rows, w := ParseDBeaver(`{"connections":{"unsupported":{"name":"Oracle","provider":"oracle"},"missing":{"name":"Missing","provider":"mysql"},"fallback":{"name":"Fallback","configuration":{"url":"jdbc:postgresql://alice:unread-fixture@db.test:444/app?ssl=true","handlers":{"ssh_tunnel":{"properties":{"host":"jump.test","userName":null,"user":"fallback-must-not-win"}},"SSL":{"enabled":true}}}}}}`)
	if len(rows) != 2 || len(w) != 1 || w[0] != "'Missing' has no host — skipped" {
		t.Fatal(rows, w)
	}
	bad := found(t, rows, "Oracle")
	if bad.Supported || bad.Kind != nil || bad.NeedsPassword || bad.Note == nil || *bad.Note != "Oracle is not supported by Otto" || bad.Params.Len() != 0 {
		t.Fatal(bad)
	}
	p := found(t, rows, "Fallback")
	eq(t, field(t, p.Params, "host"), "db.test")
	eq(t, field(t, p.Params, "port"), uint64(444))
	eq(t, field(t, p.Params, "db"), "app")
	eq(t, field(t, p.Params, "user"), "alice")
	if _, ok := p.Params.Get("tls"); ok {
		t.Fatal("upper-case handler/URL option invented TLS")
	}
	ssh := field(t, p.Params, "ssh").(*orderedjson.Object)
	if _, ok := ssh.Get("user"); ok {
		t.Fatal("present null userName incorrectly fell back to user")
	}
	if !p.NeedsPassword {
		t.Fatal("DBeaver missing stored credentials must remain explicit")
	}
}

func TestSourceDBeaverDoesNotRecoverURLDatabaseWhenExplicitHostExists(t *testing.T) {
	rows, w := ParseDBeaver(`{"connections":{"c":{"provider":"postgresql","configuration":{"host":"explicit.test","url":"jdbc:postgresql://url.test:999/reports"}}}}`)
	if len(rows) != 1 || len(w) != 0 {
		t.Fatal(rows, w)
	}
	eq(t, field(t, rows[0].Params, "host"), "explicit.test")
	for _, key := range []string{"port", "db"} {
		if _, ok := rows[0].Params.Get(key); ok {
			t.Fatal("URL incorrectly overrode explicit configuration", key)
		}
	}
}

func TestSourceNoSQLBoosterRawURIAndScalarOptions(t *testing.T) {
	rows, w := ParseNoSQLBooster(`{"connections":[{"name":"Raw","uri":"mongodb://host.test/db?tag=@literal"},{"name":"Broken","uri":{"hosts":[]}},{"name":"Options","uri":{"username":"alice","hosts":[{"host":"h","port":"22.0"}],"options":{"large":1e16,"flag":true,"empty":"","null":null,"array":[]}}}]}`)
	if len(rows) != 2 || len(w) != 1 || w[0] != "'Broken' has no hosts — skipped" {
		t.Fatal(rows, w)
	}
	raw := found(t, rows, "Raw")
	eq(t, field(t, raw.Params, "conn_string"), "mongodb://host.test/db?tag=@literal")
	if !raw.NeedsPassword {
		t.Fatal("source raw-string @ detection changed")
	}
	opt := found(t, rows, "Options")
	eq(t, field(t, opt.Params, "conn_string"), "mongodb://alice:{secret}@h:22/?large=1e+16&flag=true")
}

func TestSourceDataGripLocalMissingMalformedAndEmptyPresentUser(t *testing.T) {
	local := ParseDataGripLocal("<malformed>")
	if len(local.Users) != 0 || len(local.SSL) != 0 {
		t.Fatal(local)
	}
	local = DataGripLocal{Users: map[string]string{"fixture": ""}, SSL: map[string]bool{"fixture": true}}
	rows, w := ParseDataGrip(`<project><data-source uuid="fixture" name="Present"><driver-ref>mysql</driver-ref><jdbc-url>jdbc:mysql://h/db</jdbc-url></data-source></project>`, local)
	if len(rows) != 1 || len(w) != 0 {
		t.Fatal(rows, w)
	}
	if !rows[0].NeedsPassword {
		t.Fatal("Some(empty) user was confused with missing")
	}
	if _, ok := rows[0].Params.Get("user"); ok {
		t.Fatal("empty user parameter emitted")
	}
	equalParams(t, field(t, rows[0].Params, "tls").(*orderedjson.Object), `{"mode":"required","verify":false}`)
}

func TestSourceWorkbenchBOMAndNamespaceDeclarations(t *testing.T) {
	rows, w := ParseMySQLWorkbench("\ufeff" + `<?xml version="1.0"?><data><value struct-name="db.mgmt.Connection"><value key="parameterValues"><value key="hostName">h</value></value></value></data>`)
	if len(rows) != 1 || len(w) != 0 {
		t.Fatal("valid XML BOM rejected", rows, w)
	}
	rows, w = ParseMySQLWorkbench(`<data><value xmlns:struct-name="db.mgmt.Connection"><value key="parameterValues"><value key="hostName">h</value></value></value></data>`)
	if len(rows) != 0 || len(w) != 0 {
		t.Fatal("namespace declaration treated as attribute", rows, w)
	}
}

func TestSourceEngineMatchingUsesASCIILowercaseOnly(t *testing.T) {
	if _, e := KindForEngine("clicKhouse"); e == nil {
		t.Fatal("Unicode fold widened supported engine matching")
	}
	if k, e := KindForEngine("MONGO-mysql"); e != nil || k.String() != "mongodb" {
		t.Fatal(k, e)
	}
	if _, e := KindForEngine("unknown"); e == nil || !strings.Contains(e.Error(), "engine 'unknown'") {
		t.Fatal(e)
	}
}
