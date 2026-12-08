package connectionimport

import (
	"encoding/json"
	"os"
	"otto/internal/connectionsrepo"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, e := os.ReadFile("testdata/" + name)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func portIs(t *testing.T, p *uint16, w uint16) {
	t.Helper()
	if p == nil || *p != w {
		t.Fatal(p, w)
	}
}
func textIs(t *testing.T, p *string, w string) {
	t.Helper()
	if p == nil || *p != w {
		t.Fatal(p, w)
	}
}
func found(t *testing.T, rows []ParsedConnection, name string) ParsedConnection {
	t.Helper()
	for _, r := range rows {
		if r.Name == name {
			return r
		}
	}
	t.Fatal("missing profile", name)
	return ParsedConnection{}
}
func field(t *testing.T, o *orderedjson.Object, keys ...string) any {
	t.Helper()
	var v any = o
	for _, key := range keys {
		ob, ok := v.(*orderedjson.Object)
		if !ok {
			t.Fatal("not object", key)
		}
		v, ok = ob.Get(key)
		if !ok {
			t.Fatal("missing field", key)
		}
	}
	return v
}
func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v want %#v", got, want)
	}
}

func TestSourceJDBCMySQLFull(t *testing.T) {
	j := ParseJDBCURL("jdbc:mysql://db.example.com:3306/appdb?useSSL=true")
	if j == nil {
		t.Fatal("no JDBC")
	}
	eq(t, j.Scheme, "mysql")
	eq(t, j.Host, "db.example.com")
	portIs(t, j.Port, 3306)
	textIs(t, j.DB, "appdb")
}
func TestSourceJDBCClickHouseAndNoDB(t *testing.T) {
	j := ParseJDBCURL("jdbc:clickhouse://ch.example.com:8123")
	if j == nil {
		t.Fatal("no JDBC")
	}
	eq(t, j.Scheme, "clickhouse")
	eq(t, j.Host, "ch.example.com")
	portIs(t, j.Port, 8123)
	if j.DB != nil {
		t.Fatal(j.DB)
	}
}
func TestSourceJDBCNoPort(t *testing.T) {
	j := ParseJDBCURL("jdbc:mysql://localhost/mydb")
	if j == nil {
		t.Fatal("no JDBC")
	}
	eq(t, j.Host, "localhost")
	if j.Port != nil {
		t.Fatal(j.Port)
	}
	textIs(t, j.DB, "mydb")
}
func TestSourceJDBCUserinfoStrippedAndReplicaSet(t *testing.T) {
	j := ParseJDBCURL("jdbc:mongodb://user:pw@a.example.com:27017,b.example.com:27017/admin")
	if j == nil {
		t.Fatal("no JDBC")
	}
	eq(t, j.Host, "a.example.com")
	portIs(t, j.Port, 27017)
	textIs(t, j.DB, "admin")
}
func TestSourceJDBCIPv6(t *testing.T) {
	j := ParseJDBCURL("jdbc:mysql://[::1]:3306/db")
	if j == nil {
		t.Fatal("no JDBC")
	}
	eq(t, j.Host, "::1")
	portIs(t, j.Port, 3306)
}
func TestSourceJDBCGarbageIsNone(t *testing.T) {
	if ParseJDBCURL("not a url") != nil {
		t.Fatal("garbage accepted")
	}
	if ParseJDBCURL("jdbc:mysql://") != nil {
		t.Fatal("empty host accepted")
	}
}
func TestSourceEngineMapping(t *testing.T) {
	for _, c := range []struct {
		token string
		kind  connectionsrepo.ConnectionKind
	}{{"mysql", connectionsrepo.Mysql}, {"mysql8", connectionsrepo.Mysql}, {"mariadb", connectionsrepo.Mysql}, {"com.mysql.rdbms.mysql.driver.native", connectionsrepo.Mysql}, {"com_clickhouse", connectionsrepo.Clickhouse}, {"mongo", connectionsrepo.Mongodb}, {"redis", connectionsrepo.Redis}, {"postgresql", connectionsrepo.Postgres}, {"postgis", connectionsrepo.Postgres}} {
		kind, e := KindForEngine(c.token)
		if e != nil || kind != c.kind {
			t.Fatal(c, kind, e)
		}
	}
	for _, c := range []struct{ token, note string }{{"oracle", "Oracle"}, {"mssql", "SQL Server"}, {"sqlite", "SQLite"}} {
		_, e := KindForEngine(c.token)
		if e == nil || !strings.Contains(e.Error(), c.note) {
			t.Fatal(c, e)
		}
	}
}

func TestSourceDBeaverMySQLWithSSHTunnel(t *testing.T) {
	rows, w := ParseDBeaver(fixture(t, "dbeaver-data-sources.json"))
	if len(w) != 0 {
		t.Fatal(w)
	}
	p := found(t, rows, "Prod MySQL")
	if p.Kind == nil || *p.Kind != connectionsrepo.Mysql {
		t.Fatal(p.Kind)
	}
	if !p.Supported {
		t.Fatal("unsupported")
	}
	eq(t, field(t, p.Params, "host"), "mysql.example.com")
	eq(t, field(t, p.Params, "port"), uint64(3306))
	eq(t, field(t, p.Params, "ssh", "host"), "bastion.example.com")
	eq(t, field(t, p.Params, "ssh", "port"), uint64(22))
	eq(t, field(t, p.Params, "ssh", "user"), "deploy")
	eq(t, field(t, p.Params, "ssh", "identity_file"), "/home/me/.ssh/id_rsa")
}
func TestSourceDBeaverClickHouseWithSSL(t *testing.T) {
	rows, _ := ParseDBeaver(fixture(t, "dbeaver-data-sources.json"))
	p := found(t, rows, "Analytics CH")
	if p.Kind == nil || *p.Kind != connectionsrepo.Clickhouse {
		t.Fatal(p.Kind)
	}
	eq(t, field(t, p.Params, "host"), "ch.example.com")
	eq(t, field(t, p.Params, "port"), uint64(8443))
	eq(t, field(t, p.Params, "db"), "metrics")
	equalParams(t, field(t, p.Params, "tls").(*orderedjson.Object), `{"mode":"required","verify":false}`)
}
func TestSourceDBeaverPostgresSupported(t *testing.T) {
	rows, _ := ParseDBeaver(fixture(t, "dbeaver-data-sources.json"))
	p := found(t, rows, "Reporting PG")
	if p.Kind == nil || *p.Kind != connectionsrepo.Postgres {
		t.Fatal(p.Kind)
	}
	if !p.Supported {
		t.Fatal("unsupported")
	}
}
func TestSourceDBeaverSSHDisabledNotEmitted(t *testing.T) {
	rows, _ := ParseDBeaver(`{"connections":{"c":{"provider":"mysql","name":"X","configuration":{"host":"h","port":"3306","handlers":{"ssh_tunnel":{"enabled":false,"properties":{"host":"b","port":"22"}}}}}}}`)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	if _, ok := rows[0].Params.Get("ssh"); ok {
		t.Fatal("disabled tunnel emitted")
	}
}

func TestSourceDataGripLocalParsesUserAndSSL(t *testing.T) {
	l := ParseDataGripLocal(fixture(t, "datagrip-local.xml"))
	eq(t, l.Users["uuid-mysql"], "shopadmin")
	eq(t, l.Users["uuid-mongo"], "mongouser")
	v, ok := l.SSL["uuid-mysql"]
	if !ok || !v {
		t.Fatal(l.SSL)
	}
}
func dg(t *testing.T) []ParsedConnection {
	t.Helper()
	rows, w := ParseDataGrip(fixture(t, "datagrip-data-sources.xml"), ParseDataGripLocal(fixture(t, "datagrip-local.xml")))
	if len(w) != 0 {
		t.Fatal(w)
	}
	return rows
}
func TestSourceDataGripMySQLJoinsLocalUserAndSSL(t *testing.T) {
	p := found(t, dg(t), "MySQL Local")
	if p.Kind == nil || *p.Kind != connectionsrepo.Mysql {
		t.Fatal(p.Kind)
	}
	eq(t, field(t, p.Params, "host"), "localhost")
	eq(t, field(t, p.Params, "port"), uint64(3306))
	eq(t, field(t, p.Params, "db"), "shop")
	eq(t, field(t, p.Params, "user"), "shopadmin")
	equalParams(t, field(t, p.Params, "tls").(*orderedjson.Object), `{"mode":"required","verify":false}`)
	if !p.NeedsPassword {
		t.Fatal("password requirement lost")
	}
}
func TestSourceDataGripClickHouseNoDBNoUser(t *testing.T) {
	p := found(t, dg(t), "CH Cluster")
	if p.Kind == nil || *p.Kind != connectionsrepo.Clickhouse {
		t.Fatal(p.Kind)
	}
	eq(t, field(t, p.Params, "host"), "ch.internal")
	eq(t, field(t, p.Params, "port"), uint64(9000))
	for _, key := range []string{"db", "user", "tls"} {
		if _, ok := p.Params.Get(key); ok {
			t.Fatal("unexpected parameter", key)
		}
	}
	if p.NeedsPassword {
		t.Fatal("password unexpectedly required")
	}
}
func TestSourceDataGripMongoBuildsConnString(t *testing.T) {
	p := found(t, dg(t), "Mongo")
	if p.Kind == nil || *p.Kind != connectionsrepo.Mongodb {
		t.Fatal(p.Kind)
	}
	eq(t, field(t, p.Params, "conn_string"), "mongodb://mongouser:{secret}@mongo.example.com:27017/store")
	if !p.NeedsPassword {
		t.Fatal("password requirement lost")
	}
}
func TestSourceDataGripPostgresSupported(t *testing.T) {
	p := found(t, dg(t), "Postgres")
	if !p.Supported {
		t.Fatal("unsupported")
	}
	if p.Kind == nil || *p.Kind != connectionsrepo.Postgres {
		t.Fatal(p.Kind)
	}
}

func TestSourceNoSQLBoosterSRV(t *testing.T) {
	rows, w := ParseNoSQLBooster(fixture(t, "nosqlbooster-app.json"))
	if len(w) != 0 {
		t.Fatal(w)
	}
	p := found(t, rows, "Atlas SRV")
	if p.Kind == nil || *p.Kind != connectionsrepo.Mongodb {
		t.Fatal(p.Kind)
	}
	if !p.NeedsPassword {
		t.Fatal("password requirement lost")
	}
	cs := field(t, p.Params, "conn_string").(string)
	if !strings.HasPrefix(cs, "mongodb+srv://svcuser:{secret}@cluster0.abcde.mongodb.net/prod?") {
		t.Fatal(cs)
	}
	if !strings.Contains(cs, "authSource=admin") {
		t.Fatal(cs)
	}
	if !strings.Contains(cs, "ssl=true") {
		t.Fatal(cs)
	}
	if strings.Contains(cs, ":27017") {
		t.Fatal(cs)
	}
}
func TestSourceNoSQLBoosterReplicaSet(t *testing.T) {
	rows, _ := ParseNoSQLBooster(fixture(t, "nosqlbooster-app.json"))
	p := found(t, rows, "Replica Set")
	cs := field(t, p.Params, "conn_string").(string)
	if !strings.HasPrefix(cs, "mongodb://rsadmin:{secret}@m1.example.com:27017,m2.example.com:27017,m3.example.com:27017/?") {
		t.Fatal(cs)
	}
	if !strings.Contains(cs, "replicaSet=rs0") {
		t.Fatal(cs)
	}
	if !strings.Contains(cs, "authSource=admin") {
		t.Fatal(cs)
	}
}
func TestSourceNoSQLBoosterNoAuthOmitsSecret(t *testing.T) {
	rows, _ := ParseNoSQLBooster(fixture(t, "nosqlbooster-app.json"))
	p := found(t, rows, "Local No Auth")
	if p.NeedsPassword {
		t.Fatal("password unexpectedly required")
	}
	eq(t, field(t, p.Params, "conn_string"), "mongodb://127.0.0.1:27017/test")
}
func TestSourceJSONPortAcceptsNumberStringAndFloatString(t *testing.T) {
	for _, v := range []any{json.Number("3306"), "3306", float64(22), "22.0"} {
		want := uint16(22)
		if v == json.Number("3306") || v == "3306" {
			want = 3306
		}
		portIs(t, JSONPort(v), want)
	}
	if JSONPort("not-a-port") != nil {
		t.Fatal("invalid accepted")
	}
	if JSONPort(nil) != nil {
		t.Fatal("missing accepted")
	}
}
func TestSourceDedupeDropsIdentical(t *testing.T) {
	kind := connectionsrepo.Mysql
	v, _ := orderedjson.Decode([]byte(`{"host":"h","port":3306}`))
	p := ParsedConnection{Source: Dbeaver, Name: "Dup", Kind: &kind, Params: v.(*orderedjson.Object), Supported: true, NeedsPassword: true}
	eq(t, len(Dedupe([]ParsedConnection{p, p})), 1)
}
func TestSourceDedupeWarningsKeepsFirstSeenOrder(t *testing.T) {
	a, b := "'X' has no parseable JDBC URL — skipped", "'Y' has no host — skipped"
	eq(t, DedupeWarnings([]string{a, b, a}), []string{a, b})
}

func TestSourceNamespaceInsensitiveXMLAttributeLookup(t *testing.T) {
	rows, w := ParseMySQLWorkbench(`<data xmlns:x="urn:otto-fixture"><value x:struct-name="db.mgmt.Connection"><value x:key="name">Namespaced</value><value x:key="parameterValues"><value x:key="hostName">private.test</value></value></value></data>`)
	if len(w) != 0 || len(rows) != 1 {
		t.Fatal(rows, w)
	}
	eq(t, rows[0].Name, "Namespaced")
	eq(t, field(t, rows[0].Params, "host"), "private.test")
}
