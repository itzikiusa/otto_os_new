package brokersrepo

import (
	"context"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func TestSourceClusterCRUDRoundTrip(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	u, e := identity.New(s).Create(ctx, "u", "unused", "U", false)
	if e != nil {
		t.Fatal(e)
	}
	r := NewClusters(s)
	a, e := r.Create(ctx, NewBrokerCluster{Name: "local", BootstrapServers: "localhost:9092", SecurityProtocol: "plaintext", Environment: "dev", CreatedBy: u.ID})
	if e != nil || a.Name != "local" || a.SecretRef != nil {
		t.Fatal(a, e)
	}
	list, e := r.ListVisible(ctx, "unrelated")
	if e != nil || len(list) != 1 {
		t.Fatal(list, e)
	}
	v := UpdateBrokerCluster{Name: "prod-cluster", BootstrapServers: "broker:9093", SecurityProtocol: "sasl_ssl", SASLMechanism: ptr("scram_sha_256"), SASLUsername: ptr("svc"), SchemaRegistryURL: ptr("http://sr:8081"), MetricsURL: ptr("http://broker:9644/metrics"), Color: ptr("#ff5f57"), SSHConfig: ptr(ptr(`{"host":"bastion","port":22,"user":"ec2-user"}`)), SecretRef: ptr(ptr("broker-" + a.ID)), Environment: ptr("prod"), ReadOnly: ptr(true)}
	a, e = r.Update(ctx, a.ID, v)
	if e != nil || a.Name != "prod-cluster" || a.SecurityProtocol != "sasl_ssl" || a.SASLMechanism == nil || *a.SASLMechanism != "scram_sha_256" || a.SecretRef == nil || a.SSHConfig == nil || !strings.Contains(*a.SSHConfig, "bastion") || a.Environment != "prod" || !a.ReadOnly {
		t.Fatal(a, e)
	}
	v.SSHConfig = ptr[*string](nil)
	v.SecretRef = ptr[*string](nil)
	v.Environment = nil
	v.ReadOnly = nil
	a, e = r.Update(ctx, a.ID, v)
	if e != nil || a.SecretRef != nil || a.SSHConfig != nil || a.Environment != "prod" || !a.ReadOnly {
		t.Fatal(a, e)
	}
	if e = r.Delete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Get(ctx, a.ID); !missing(e) {
		t.Fatal(e)
	}
	if e = r.Delete(ctx, a.ID); e != nil {
		t.Fatal("delete is idempotent", e)
	}
}
func TestClustersStrictStoredTimestampAndAtomicFlags(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	u, e := identity.New(s).Create(ctx, "u", "unused", "U", false)
	if e != nil {
		t.Fatal(e)
	}
	r := NewClusters(s)
	a, e := r.Create(ctx, NewBrokerCluster{Name: "c", BootstrapServers: "fixture", SecurityProtocol: "plaintext", Environment: "dev", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec("UPDATE broker_clusters SET created_at=? WHERE id=?", "2016-12-31T23:59:60.123400+00:00", a.ID); e != nil {
		t.Fatal(e)
	}
	a, e = r.Get(ctx, a.ID)
	if e != nil || !a.CreatedAt.LeapSecond() {
		t.Fatal(a, e)
	}
	if _, e = s.Writer.Exec("CREATE TRIGGER fail_atomic_broker BEFORE UPDATE ON broker_clusters WHEN NEW.environment='prod' BEGIN SELECT RAISE(ABORT,'fixture atomic failure'); END"); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Update(ctx, a.ID, UpdateBrokerCluster{Name: "changed", BootstrapServers: "production", SecurityProtocol: "ssl", Environment: ptr("prod"), ReadOnly: ptr(true), SecretRef: ptr(ptr("ref"))}); e == nil {
		t.Fatal("expected trigger failure")
	}
	a, e = r.Get(ctx, a.ID)
	if e != nil || a.Name != "c" || a.Environment != "dev" || a.ReadOnly || a.SecretRef != nil {
		t.Fatal(a, e)
	}
	if _, e = s.Writer.Exec("UPDATE broker_clusters SET created_at='bad' WHERE id=?", a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.ListVisible(ctx, "any"); e == nil {
		t.Fatal("bad rows must fail entire list")
	}
	if _, e = r.Update(ctx, "missing", UpdateBrokerCluster{}); !missing(e) {
		t.Fatal(e)
	}
}
func TestAuditAppendsOrderedDetailAndEnforcesUserFK(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	u, e := identity.New(s).Create(ctx, "u", "unused", "U", false)
	if e != nil {
		t.Fatal(e)
	}
	r := NewAudit(s)
	v := orderedjson.New()
	v.Set("z", 1)
	v.Set("a", "<fixture>")
	if e = r.Record(ctx, "cluster", u.ID, "produce", v); e != nil {
		t.Fatal(e)
	}
	if e = r.Record(ctx, "cluster", u.ID, "delete_topic", nil); e != nil {
		t.Fatal(e)
	}
	rows, e := s.Reader.Query("SELECT operation,detail,performed_at FROM broker_write_audit ORDER BY rowid")
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var op, detail, ts string
		if e = rows.Scan(&op, &detail, &ts); e != nil {
			t.Fatal(e)
		}
		if _, e = timestamp(ts); e != nil {
			t.Fatal(e)
		}
		got = append(got, op+":"+detail)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	if len(got) != 2 || got[0] != `produce:{"z":1,"a":"<fixture>"}` || got[1] != "delete_topic:null" {
		t.Fatal(got)
	}
	if e = r.Record(ctx, "cluster", "missing-user", "produce", nil); e == nil {
		t.Fatal("expected actual foreign key rejection")
	}
}
func TestWorkspaceVisibilityAndSourceGlobalSectionQuirk(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	u, e := identity.New(s).Create(ctx, "u", "unused", "U", false)
	if e != nil {
		t.Fatal(e)
	}
	wr := workspaces.New(s)
	a, e := wr.Create(ctx, "a", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	b, e := wr.Create(ctx, "b", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	r := NewClusters(s)
	for _, v := range []struct {
		name string
		ws   *string
	}{{"z-global", nil}, {"a-own", &a.ID}, {"b-other", &b.ID}} {
		if _, e = r.Create(ctx, NewBrokerCluster{WorkspaceID: v.ws, Name: v.name, BootstrapServers: "fixture", SecurityProtocol: "plaintext", Environment: "dev", CreatedBy: u.ID}); e != nil {
			t.Fatal(e)
		}
	}
	list, e := r.ListVisible(ctx, a.ID)
	if e != nil || len(list) != 2 || list[0].Name != "a-own" || list[1].Name != "z-global" {
		t.Fatal(list, e)
	}
	if list, e = r.ListVisible(ctx, "unknown"); e != nil || len(list) != 1 || list[0].Name != "z-global" {
		t.Fatal(list, e)
	}
	if _, e = s.Writer.Exec("INSERT INTO connection_sections (id,workspace_id,parent_id,name,position,created_by,created_at) VALUES ('section',?,NULL,'s',0,?,?)", a.ID, u.ID, "2030-01-01T00:00:00+00:00"); e != nil {
		t.Fatal(e)
	}
	global, e := r.Create(ctx, NewBrokerCluster{Name: "global-section", BootstrapServers: "fixture", SecurityProtocol: "opaque", Environment: "unrecognized", CreatedBy: u.ID, SectionID: ptr("section")})
	if e != nil || global.SectionID == nil || *global.SectionID != "section" || global.SecurityProtocol != "opaque" || global.Environment != "unrecognized" {
		t.Fatal(global, e)
	}
	if _, e = s.Writer.Exec("DELETE FROM connection_sections WHERE id='section'"); e != nil {
		t.Fatal(e)
	}
	global, e = r.Get(ctx, global.ID)
	if e != nil || global.SectionID != nil {
		t.Fatal(global, e)
	}
}
