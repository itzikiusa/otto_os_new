package connectionexport

import (
	"encoding/json"
	"encoding/xml"
	"otto/internal/connectionimport"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func profile(k string) Profile {
	v, _ := orderedjson.Decode([]byte(`{"id":"id-` + k + `","name":"Example \"quoted\", café","kind":"` + k + `","workspace_id":"ws-a","params":{"host":"db.example.test","port":3306,"user":"alice","db":"app","advanced":{"retained":true}},"secret_ref":"opaque-key","first_command":null,"environment":"prod","read_only":true}`))
	pw := "p@ss:/%\"雪"
	return Profile{v.(*orderedjson.Object), &pw}
}
func params(p Profile) *orderedjson.Object {
	v, _ := p.Record.Get("params")
	return v.(*orderedjson.Object)
}
func obj(raw string) *orderedjson.Object {
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		panic(e)
	}
	return v.(*orderedjson.Object)
}
func doc(t *testing.T, s string) any {
	t.Helper()
	var v any
	if e := json.Unmarshal([]byte(s), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func render(t *testing.T, f string, p []Profile, include bool) Result {
	t.Helper()
	r, e := Render(f, p, include)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func TestSourceJSONPreservesAllKindsAndAdvancedFieldsButDefaultNeverLeaksCredentials(t *testing.T) {
	ps := []Profile{}
	for _, k := range []string{"ssh", "mysql", "redis", "mongodb", "clickhouse", "postgres", "custom"} {
		ps = append(ps, profile(k))
	}
	params(ps[3]).Set("conn_string", "mongodb://a:legacy%40secret@one:27017,two:27018/db?authSource=admin&password=hidden")
	params(ps[0]).Set("nested", obj(`{"password":"nested-secret","token":"token-secret"}`))
	r := render(t, "json", ps, false)
	if r.ExportedConnections != 7 {
		t.Fatal(r.ExportedConnections)
	}
	for _, secret := range []string{"opaque-key", "legacy%40secret", "hidden", "nested-secret", "token-secret", "p@ss"} {
		if strings.Contains(r.Files[0].Content, secret) {
			t.Fatal("secret escaped")
		}
	}
	rows := doc(t, r.Files[0].Content).(map[string]any)["connections"].([]any)
	if len(rows) != 7 || rows[0].(map[string]any)["params"].(map[string]any)["advanced"].(map[string]any)["retained"] != true || r.ContainsPasswords {
		t.Fatal("lost config")
	}
}
func TestSourceExplicitJSONAndCSVPreservePasswordAndJSONCellsLosslessly(t *testing.T) {
	p := profile("custom")
	j := render(t, "json", []Profile{p}, true)
	row := doc(t, j.Files[0].Content).(map[string]any)["connections"].([]any)[0].(map[string]any)
	if row["password"] != *p.Password {
		t.Fatal("password changed")
	}
	c := render(t, "csv", []Profile{p}, true)
	rows, e := ParseCSV(c.Files[0].Content)
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(doc(t, rows[1][4]), row) || !c.ContainsPasswords {
		t.Fatal("CSV changed JSON")
	}
}
func TestSourceWorkbenchXMLIsParseableAndPasswordGoesOnlyInOptInSidecar(t *testing.T) {
	p := profile("mysql")
	params(p).Set("tls", obj(`{"mode":"required","verify":true,"ca_file":"/tmp/a&b.pem"}`))
	plain := render(t, "mysql_workbench", []Profile{p}, false)
	if len(plain.Files) != 1 {
		t.Fatal("unexpected sidecar")
	}
	d := xml.NewDecoder(strings.NewReader(plain.Files[0].Content))
	for {
		_, e := d.Token()
		if e != nil {
			if e.Error() != "EOF" {
				t.Fatal(e)
			}
			break
		}
	}
	if !strings.Contains(plain.Files[0].Content, `key="useSSL">4</value>`) || !strings.Contains(plain.Files[0].Content, "Example &quot;quoted&quot;, café") {
		t.Fatal("effective name/TLS lost")
	}
	parsed, warnings := connectionimport.ParseMySQLWorkbench(plain.Files[0].Content)
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	if len(parsed) != 1 {
		t.Fatal(parsed)
	}
	if name, _ := p.Record.Get("name"); parsed[0].Name != name {
		t.Fatal(parsed[0].Name)
	}
	tls, ok := parsed[0].Params.Get("tls")
	if !ok {
		t.Fatal("imported TLS missing")
	}
	if verify, _ := tls.(*orderedjson.Object).Get("verify"); verify != true {
		t.Fatal("imported verification changed", verify)
	}
	s := render(t, "mysql_workbench", []Profile{p}, true)
	if len(s.Files) != 2 || strings.Contains(s.Files[0].Content, "p@ss") {
		t.Fatal("XML credential leak")
	}
	if doc(t, s.Files[1].Content).(map[string]any)["connections"].([]any)[0].(map[string]any)["password"] != *p.Password {
		t.Fatal("sidecar changed password")
	}
}
func TestSourceNoSQLBoosterURIKeepsReplicaTopologyAndEncodesPassword(t *testing.T) {
	p := profile("mongodb")
	params(p).Set("conn_string", "mongodb://alice:{secret}@one:27017,two:27018/db?authSource=admin&tls=true")
	s := render(t, "nosqlbooster", []Profile{p}, true)
	if !strings.Contains(s.Files[0].Content, "alice:p%40ss%3A%2F%25%22%E9%9B%AA@one:27017,two:27018") {
		t.Fatal("URI password changed")
	}
	plain := render(t, "nosqlbooster", []Profile{p}, false)
	if strings.Contains(plain.Files[0].Content, "{secret}") || !strings.Contains(plain.Files[0].Content, "mongodb://alice@one:27017,two:27018/db?authSource=admin&tls=true") {
		t.Fatal("URI topology changed")
	}
}
func TestSourceDBeaverCSVRoundTripsQuotesNewlinesPasswordsAndDriverSpecificURI(t *testing.T) {
	p := profile("mysql")
	p.Record.Set("name", "quoted,\"name\"\nnext")
	r := render(t, "dbeaver_mysql", []Profile{p}, true)
	rows, e := ParseCSV(r.Files[0].Content)
	if e != nil || rows[1][0] != "quoted,\"name\"\nnext" || rows[1][7] != *p.Password || !strings.HasPrefix(rows[1][5], "jdbc:mysql://") {
		t.Fatal("CSV roundtrip", e)
	}
}
func TestSourceRedisInsightNativeJSONCarriesAuthTLSAndDBWithoutSecretsByDefault(t *testing.T) {
	p := profile("redis")
	p.Record.Set("params", obj(`{"host":"cache.test","port":6380,"user":"acl","db":2,"tls":{"mode":"required","verify":true}}`))
	plain := render(t, "redisinsight", []Profile{p}, false)
	v := doc(t, plain.Files[0].Content).([]any)[0].(map[string]any)
	if v["connectionType"] != "STANDALONE" || v["db"] != float64(2) || v["tls"] != true || v["username"] != "acl" {
		t.Fatal(v)
	}
	if _, ok := v["password"]; ok {
		t.Fatal("default secret escaped")
	}
	s := render(t, "redisinsight", []Profile{p}, true)
	if doc(t, s.Files[0].Content).([]any)[0].(map[string]any)["password"] != *p.Password {
		t.Fatal("password lost")
	}
}
func TestSourceNativeSkipsIncompatibleKindsAndUnsupportedTransportExplicitly(t *testing.T) {
	m := profile("mongodb")
	params(m).Set("jump", "bastion")
	r := render(t, "nosqlbooster", []Profile{profile("mysql"), m}, true)
	if r.TotalConnections != 2 || r.ExportedConnections != 0 || len(r.Skipped) != 2 || r.ContainsPasswords {
		t.Fatal(r)
	}
	if _, e := Render("unknown", nil, false); e == nil {
		t.Fatal("unknown accepted")
	}
}
func TestSourceNativeDatabaseAliasTLSShorthandAndIPv6PreserveEffectiveConfig(t *testing.T) {
	r := profile("redis")
	r.Record.Set("params", obj(`{"host":"::1","database":"4","secure":true}`))
	rows := doc(t, render(t, "redisinsight", []Profile{r}, false).Files[0].Content).([]any)
	v := rows[0].(map[string]any)
	if v["host"] != "::1" || v["port"] != float64(6379) || v["db"] != float64(4) || v["tls"] != true {
		t.Fatal(v)
	}
	m := profile("mysql")
	m.Record.Set("params", obj(`{"host":"::1","database":"schema one","secure":true}`))
	csv, _ := ParseCSV(render(t, "dbeaver_mysql", []Profile{m}, false).Files[0].Content)
	if csv[1][4] != "schema one" || csv[1][5] != "jdbc:mysql://[::1]:3306/schema%20one?sslMode=VERIFY_IDENTITY" {
		t.Fatal(csv)
	}
	params(m).Set("ssl", true)
	if len(render(t, "dbeaver_mysql", []Profile{m}, false).Skipped) != 1 {
		t.Fatal("legacy TLS accepted")
	}
}
func TestSourceNativeURIListUsesDocumentedCommentsAndCSVNeverChangesFormulaLikePasswords(t *testing.T) {
	p := profile("mongodb")
	params(p).Set("conn_string", "mongodb+srv://alice:{secret}@cluster.test/app")
	if !strings.HasPrefix(render(t, "nosqlbooster", []Profile{p}, false).Files[0].Content, "// ") {
		t.Fatal("comment absent")
	}
	p = profile("mysql")
	pw := "=formula,\"line\"\nnext"
	p.Password = &pw
	rows, _ := ParseCSV(render(t, "dbeaver_mysql", []Profile{p}, true).Files[0].Content)
	if rows[1][7] != pw {
		t.Fatal("formula changed")
	}
}
func TestSourceMongoURIPrecedenceAndDiscreteAuthOptionsMatchRuntime(t *testing.T) {
	p := profile("mongodb")
	p.Record.Set("params", obj(`{"conn_string":"mongodb://host.test/app?tls=false","secure":true}`))
	if !strings.Contains(render(t, "nosqlbooster", []Profile{p}, false).Files[0].Content, "mongodb://host.test/app?tls=false\n") {
		t.Fatal("URI precedence changed")
	}
	p.Record.Set("params", obj(`{"host":"mongo.test","database":"app","user":"alice","auth_source":"auth db","replica_set":"set one","secure":true}`))
	if !strings.Contains(render(t, "nosqlbooster", []Profile{p}, true).Files[0].Content, "mongo.test:27017/app?tls=true&authSource=auth%20db&replicaSet=set%20one") {
		t.Fatal("options changed")
	}
}
func TestSourceOpaqueMarkersNeverExportAndInlinePrivateKeysRequireOptIn(t *testing.T) {
	p := profile("redis")
	params(p).Set("db", json.Number("0"))
	params(p).Set("credentials", obj(`{"$secret":"opaque-marker-reference"}`))
	params(p).Set("tls", obj(`{"mode":"required","ca_cert":"public certificate","client_cert":"public client cert","client_key":"private fixture key"}`))
	plain := render(t, "json", []Profile{p}, false)
	if !strings.Contains(plain.Files[0].Content, "public certificate") || strings.Contains(plain.Files[0].Content, "private fixture key") {
		t.Fatal("certificate redaction")
	}
	if strings.Contains(render(t, "json", []Profile{p}, true).Files[0].Content, "opaque-marker-reference") {
		t.Fatal("opaque escaped")
	}
	r := render(t, "redisinsight", []Profile{p}, true)
	if r.ExportedConnections != 1 || doc(t, r.Files[0].Content).([]any)[0].(map[string]any)["clientCert"].(map[string]any)["key"] != "private fixture key" {
		t.Fatal("native identity lost")
	}
}
