package normalize

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestEKSSourceClusterAndNodegroupFixtures(t *testing.T) {
	names := ClusterNames(ec2Value(t, `{"clusters":["prod-eu","staging",null,3,"","prod-eu"]}`))
	if !reflect.DeepEqual(names, []string{"prod-eu", "staging", "", "prod-eu"}) {
		t.Fatal(names)
	}
	c := NormalizeEKSCluster(ec2Value(t, `{"cluster":{"name":"prod-eu","arn":"arn:aws:eks:eu-west-1:123456789012:cluster/prod-eu","createdAt":"2023-02-01T10:00:00+00:00","version":"1.29","endpoint":"https://ABC.gr7.eu-west-1.eks.amazonaws.com","status":"ACTIVE"}}`))
	if c == nil || c.Name != "prod-eu" || ec2Text(c.Version) != "1.29" || c.Status != "ACTIVE" || c.ARN == nil || c.Endpoint == nil || ec2Text(c.CreatedAt) != "2023-02-01T10:00:00+00:00" {
		t.Fatal(c)
	}
	g := NormalizeNodegroup(ec2Value(t, `{"nodegroup":{"nodegroupName":"workers","status":"ACTIVE","scalingConfig":{"minSize":1,"maxSize":5,"desiredSize":3},"instanceTypes":["m5.large"],"amiType":"AL2_x86_64"}}`))
	if g == nil || g.Name != "workers" || g.Status != "ACTIVE" || g.Min == nil || *g.Min != 1 || g.Max == nil || *g.Max != 5 || g.Desired == nil || *g.Desired != 3 || !reflect.DeepEqual(g.InstanceTypes, []string{"m5.large"}) || ec2Text(g.AMIType) != "AL2_x86_64" {
		t.Fatal(g)
	}
}
func TestEKSOptionalShapesNumericStrictnessAndEmptyArrays(t *testing.T) {
	for _, v := range []any{nil, false, ec2Value(t, `{"cluster":{}}`), ec2Value(t, `{"cluster":{"name":1}}`)} {
		if NormalizeEKSCluster(v) != nil {
			t.Fatal(v)
		}
	}
	c := NormalizeEKSCluster(ec2Value(t, `{"cluster":{"name":"","status":null,"createdAt":1700000000}}`))
	if c == nil || c.Name != "" || c.Status != "UNKNOWN" || c.CreatedAt != nil {
		t.Fatal(c)
	}
	wire := ec2JSON(t, c)
	if len(wire) != 6 || wire["created_at"] != nil || wire["arn"] != nil {
		t.Fatal(wire)
	}
	for _, raw := range []string{"-1", "-0", "1.0", "1e0", "18446744073709551616", `"3"`, "true", "null"} {
		g := NormalizeNodegroup(ec2Value(t, `{"nodegroup":{"nodegroupName":"x","scalingConfig":{"minSize":`+raw+`,"maxSize":`+raw+`,"desiredSize":`+raw+`}}}`))
		if g == nil || g.Min != nil || g.Max != nil || g.Desired != nil {
			t.Fatalf("number %s normalized=%+v", raw, g)
		}
	}
	g := NormalizeNodegroup(ec2Value(t, `{"nodegroup":{"nodegroupName":"","status":false,"scalingConfig":{"minSize":0,"maxSize":18446744073709551615},"instanceTypes":[3,"",null,"x","x"],"amiType":false}}`))
	if g == nil || g.Status != "UNKNOWN" || g.Min == nil || *g.Min != 0 || g.Max == nil || *g.Max != ^uint64(0) || !reflect.DeepEqual(g.InstanceTypes, []string{"", "x", "x"}) || g.AMIType != nil {
		t.Fatal(g)
	}
	empty := NormalizeNodegroup(ec2Value(t, `{"nodegroup":{"nodegroupName":"x"}}`))
	wire = ec2JSON(t, empty)
	if wire["instance_types"] == nil || len(wire["instance_types"].([]any)) != 0 {
		t.Fatal(wire)
	}
	for _, v := range []any{nil, ec2Value(t, `{"clusters":false}`)} {
		if got := ClusterNames(v); got == nil || len(got) != 0 {
			t.Fatal(got)
		}
	}
	raw, e := json.Marshal(ClusterDetail{Cluster: map[string]any{"raw": true}, Nodegroups: []Nodegroup{*empty}})
	if e != nil || !strings.Contains(string(raw), `"nodegroups":[`) {
		t.Fatalf("detail=%s %v", raw, e)
	}
}
func TestEKSClusterNameSourceValidation(t *testing.T) {
	for _, name := range []string{"prod-eu_1", "-", "_", "1first", strings.Repeat("a", 100)} {
		if e := ValidateClusterName(name); e != nil {
			t.Fatal(name, e)
		}
	}
	for _, name := range []string{"bad name", "", strings.Repeat("a", 101), "é", "a.b", "x/y", "a\x00b"} {
		ec2Invalid(t, ValidateClusterName(name), "invalid EKS cluster name '"+name+"'")
	}
}

func TestEKSSourceZeroDTOsEmitEmptyArraysAndNullOptionals(t *testing.T) {
	wire := ec2JSON(t, Nodegroup{})
	if len(wire) != 7 || wire["desired"] != nil || wire["min"] != nil || wire["max"] != nil || wire["ami_type"] != nil || wire["instance_types"] == nil || len(wire["instance_types"].([]any)) != 0 {
		t.Fatal(wire)
	}
	wire = ec2JSON(t, EKSClustersResp{})
	if wire["clusters"] == nil || len(wire["clusters"].([]any)) != 0 {
		t.Fatal(wire)
	}
	wire = ec2JSON(t, ClusterDetail{})
	if len(wire) != 2 || wire["cluster"] != nil || wire["nodegroups"] == nil || len(wire["nodegroups"].([]any)) != 0 {
		t.Fatal(wire)
	}
	if NormalizeNodegroup(ec2Value(t, `{"nodegroup":{"nodegroupName":null}}`)) != nil || NormalizeNodegroup(nil) != nil {
		t.Fatal("missing nodegroup name accepted")
	}
}
