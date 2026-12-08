package connectionimport

import (
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/connectionsrepo"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func equalParams(t *testing.T, got *orderedjson.Object, want string) {
	t.Helper()
	raw, err := orderedjson.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := orderedjson.Decode([]byte(want))
	if err != nil {
		t.Fatal(err)
	}
	// Value equality ignores object insertion order, as serde_json::Value does.
	expectedRaw, err := orderedjson.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	var actualValue, expectedValue any
	if err := json.Unmarshal(raw, &actualValue); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(expectedRaw, &expectedValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actualValue, expectedValue) {
		t.Fatalf("params %s", raw)
	}
}

func TestSourceWorkbenchNormalAndSSL(t *testing.T) {
	raw, err := os.ReadFile("testdata/workbench-connections.xml")
	if err != nil {
		t.Fatal(err)
	}
	rows, warnings := ParseMySQLWorkbench(string(raw))
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	a := rows[0]
	if a.Name != "Local App DB" {
		t.Fatal(a.Name)
	}
	if a.Kind == nil || *a.Kind != connectionsrepo.Mysql {
		t.Fatal(a.Kind)
	}
	if !a.Supported {
		t.Fatal("supported false")
	}
	if !a.NeedsPassword {
		t.Fatal("password requirement lost")
	}
	equalParams(t, a.Params, `{"host":"db.example.com","port":3306,"user":"appuser","db":"appdb"}`)
	b := rows[1]
	if b.Name != "Secure DB (SSL)" {
		t.Fatal(b.Name)
	}
	equalParams(t, b.Params, `{"host":"secure.example.com","port":3307,"user":"admin","tls":{"mode":"required","verify":false,"ca_cert":"/etc/ssl/ca.pem"}}`)
}

func TestSourceWorkbenchSSLLevelsMapToModeAndVerify(t *testing.T) {
	for _, c := range []struct {
		level  int
		mode   string
		verify bool
	}{{1, "preferred", false}, {2, "required", false}, {3, "required", true}, {4, "required", true}} {
		raw := fmt.Sprintf(`<?xml version="1.0"?><data><value type="list"><value type="object" struct-name="db.mgmt.Connection" id="X"><value type="dict" key="parameterValues"><value type="string" key="hostName">h</value><value type="int" key="port">3306</value><value type="int" key="useSSL">%d</value></value><value type="string" key="name">c</value></value></value></data>`, c.level)
		rows, warnings := ParseMySQLWorkbench(raw)
		if len(rows) != 1 || len(warnings) != 0 {
			t.Fatal(rows, warnings)
		}
		v, _ := rows[0].Params.Get("tls")
		tls := v.(*orderedjson.Object)
		if mode, _ := tls.Get("mode"); mode != c.mode {
			t.Fatal(c.level, mode)
		}
		if verify, _ := tls.Get("verify"); verify != c.verify {
			t.Fatal(c.level, verify)
		}
	}
}

func TestSourceWorkbenchMissingHostSkipped(t *testing.T) {
	raw := `<?xml version="1.0"?><data><value type="object" struct-name="db.mgmt.Connection"><value type="dict" key="parameterValues"><value type="string" key="userName">x</value></value><value type="string" key="name">No Host</value></value></data>`
	rows, warnings := ParseMySQLWorkbench(raw)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	if len(warnings) != 1 {
		t.Fatal(warnings)
	}
	if !strings.Contains(warnings[0], "No Host") {
		t.Fatal(warnings)
	}
}

func TestWorkbenchProvidedContentNeverResolvesExternalEntities(t *testing.T) {
	for _, raw := range []string{`<data>`, `<!DOCTYPE data [<!ENTITY x SYSTEM "file:///private-fixture-only">]><data>&x;</data>`, `<data/><data/>`} {
		rows, warnings := ParseMySQLWorkbench(raw)
		if len(rows) != 0 || len(warnings) != 1 {
			t.Fatal("invalid XML accepted", rows, warnings)
		}
	}
}

func TestWorkbenchTextNodesAndNumericParseFailuresMatchSource(t *testing.T) {
	rows, warnings := ParseMySQLWorkbench(`<data><value struct-name="db.mgmt.Connection"><value key="name">One<![CDATA[ & ]]>&amp; Two</value><value key="parameterValues"><value key="hostName">db<![CDATA[.example]]>.test</value><value key="port">+3306</value><value key="useSSL">9223372036854775808</value></value></value></data>`)
	if len(rows) != 1 || len(warnings) != 0 {
		t.Fatal(rows, warnings)
	}
	if rows[0].Name != "One & & Two" {
		t.Error("adjacent text/CDATA lost", rows[0].Name)
	}
	equalParams(t, rows[0].Params, `{"host":"db.example.test","port":3306}`)
}
