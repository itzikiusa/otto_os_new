package normalize

import (
	"encoding/json"
	"strings"
	"testing"
)

const rdsDescribe = `{"DBInstances":[{"DBInstanceIdentifier":"orders-db","DBInstanceClass":"db.r6g.large","Engine":"postgres","DBInstanceStatus":"available","MasterUsername":"app","DBName":"orders","Endpoint":{"Address":"orders-db.abc.eu-west-1.rds.amazonaws.com","Port":5432},"AllocatedStorage":100,"InstanceCreateTime":"2024-01-10T08:00:00+00:00","AvailabilityZone":"eu-west-1a","MultiAZ":true,"EngineVersion":"15.4","PubliclyAccessible":false,"StorageType":"gp3","TagList":[{"Key":"env","Value":"prod"},{"Key":"team","Value":"payments"}]},{"DBInstanceIdentifier":"scratch","Engine":"mysql","DBInstanceStatus":"stopped"}]}`

func TestRDSSourceNormalizeAndFilterFixtures(t *testing.T) {
	list := NormalizeRDSInstances(ec2Value(t, rdsDescribe))
	if len(list) != 2 {
		t.Fatal(list)
	}
	a, b := list[0], list[1]
	if a.Identifier != "orders-db" || ec2Text(a.Engine) != "postgres" || ec2Text(a.EngineVersion) != "15.4" || ec2Text(a.Class) != "db.r6g.large" || a.Status != "available" || ec2Text(a.AZ) != "eu-west-1a" || !a.MultiAZ || a.StorageGB == nil || *a.StorageGB != 100 || ec2Text(a.StorageType) != "gp3" || ec2Text(a.Endpoint) != "orders-db.abc.eu-west-1.rds.amazonaws.com" || a.Port == nil || *a.Port != 5432 || ec2Text(a.DBName) != "orders" || ec2Text(a.MasterUsername) != "app" || a.PubliclyAccessible || a.Tags["team"] != "payments" {
		t.Fatalf("rds=%+v", a)
	}
	if b.Status != "stopped" || b.Endpoint != nil || b.Port != nil || b.StorageGB != nil || b.MultiAZ {
		t.Fatal(b)
	}
	for _, q := range []string{"POSTGRES", "r6g", "rds.amazonaws", "orders", ""} {
		if !RDSMatchesQuery(a, q) {
			t.Fatal(q)
		}
	}
	if RDSMatchesQuery(b, "orders") || RDSMatchesQuery(a, "payments") || RDSMatchesQuery(a, " POSTGRES ") {
		t.Fatal("query fields/trim drift")
	}
	wire := ec2JSON(t, b)
	if len(wire) != 16 || wire["port"] != nil || wire["tags"] == nil {
		t.Fatal(wire)
	}
	if got := NormalizeRDSInstances(nil); got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}
func TestRDSAsU64StrictnessPortBoundsAndTagLastWins(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		storage bool
		port    bool
	}{
		{"0", true, true}, {"65535", true, true}, {"65536", true, false}, {"18446744073709551615", true, false}, {"18446744073709551616", false, false}, {"-1", false, false}, {"-0", false, false}, {"1.0", false, false}, {"1e0", false, false}, {`"1"`, false, false}, {"null", false, false}, {"true", false, false},
	} {
		v := ec2Value(t, `{"DBInstanceIdentifier":"a","AllocatedStorage":`+tc.raw+`,"Endpoint":{"Port":`+tc.raw+`}}`)
		got := NormalizeRDSInstance(v)
		if got == nil || (got.StorageGB != nil) != tc.storage || (got.Port != nil) != tc.port {
			t.Fatalf("%s got=%+v", tc.raw, got)
		}
	}
	a := NormalizeRDSInstance(ec2Value(t, `{"DBInstanceIdentifier":"","DBInstanceStatus":false,"MultiAZ":"true","PubliclyAccessible":1,"TagList":[{"Key":"Name","Value":"first"},{"Key":"Name","Value":false},{"Key":"x","Value":"y"}]}`))
	if a == nil || a.Identifier != "" || a.Status != "unknown" || a.MultiAZ || a.PubliclyAccessible || a.Tags["Name"] != "" || a.Tags["x"] != "y" {
		t.Fatal(a)
	}
	for _, v := range []any{nil, json.Number("1"), ec2Value(t, `{"DBInstanceIdentifier":false}`)} {
		if NormalizeRDSInstance(v) != nil {
			t.Fatal(v)
		}
	}
}
func TestRDSIdentifierPreservesSourcePermissiveBounds(t *testing.T) {
	for _, id := range []string{"orders-db", "a", "A--", "Z9-", strings.Repeat("x", 63)} {
		if e := ValidateRDSIdentifier(id); e != nil {
			t.Fatal(id, e)
		}
	}
	for _, id := range []string{"1abc", "bad_name", "", strings.Repeat("x", 64), "é", "a.b", " a"} {
		ec2Invalid(t, ValidateRDSIdentifier(id), "invalid DB instance identifier '"+id+"'")
	}
}

func TestRDSSourceEmptyWrappersAndOnlyDeclaredQueryFields(t *testing.T) {
	if got := ec2JSON(t, RDSInstancesResp{})["instances"]; got == nil || len(got.([]any)) != 0 {
		t.Fatal(got)
	}
	wire := ec2JSON(t, RDSDetail{})
	if wire["tags"] == nil || wire["raw"] != nil || len(wire) != 17 {
		t.Fatal(wire)
	}
	db := "only-db-name"
	version := "only-version"
	master := "only-master"
	i := RDSInstance{Identifier: "id", DBName: &db, EngineVersion: &version, MasterUsername: &master}
	if !RDSMatchesQuery(i, "ONLY-DB") || RDSMatchesQuery(i, "only-version") || RDSMatchesQuery(i, "only-master") {
		t.Fatal("source query field selection drift")
	}
	i.Identifier = "Kube"
	if RDSMatchesQuery(i, "kube") {
		t.Fatal("Unicode lowercasing invented")
	}
	for _, value := range []any{uint64(^uint64(0)), int64(0), int32(17)} {
		got := NormalizeRDSInstance(map[string]any{"DBInstanceIdentifier": "id", "AllocatedStorage": value})
		if got.StorageGB == nil {
			t.Fatalf("native JSON integer rejected=%T %v", value, value)
		}
	}
	for _, value := range []any{float64(3), float32(3), int64(-1), json.Number("-0"), json.Number("1.0")} {
		got := NormalizeRDSInstance(map[string]any{"DBInstanceIdentifier": "id", "AllocatedStorage": value})
		if got.StorageGB != nil {
			t.Fatalf("non-u64 accepted=%T %v", value, value)
		}
	}
}
