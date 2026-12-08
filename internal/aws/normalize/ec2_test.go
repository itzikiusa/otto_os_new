package normalize

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"otto/internal/core"
)

func ec2Value(t *testing.T, raw string) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var v any
	if e := d.Decode(&v); e != nil {
		t.Fatal(e)
	}
	return v
}
func ec2Text(p *string) string {
	if p == nil {
		return "<none>"
	}
	return *p
}
func ec2JSON(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	var out map[string]any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if e = d.Decode(&out); e != nil {
		t.Fatal(e)
	}
	return out
}
func ec2Invalid(t *testing.T, e error, want string) {
	t.Helper()
	var c core.Error
	if !errors.As(e, &c) || c.Kind != core.Invalid || c.Detail != want {
		t.Fatalf("invalid error=%v want=%q", e, want)
	}
}

const ec2Describe = `{"Reservations":[{"Instances":[{"InstanceId":"i-0abc123456789def0","InstanceType":"t3.medium","State":{"Code":16,"Name":"running"},"Placement":{"AvailabilityZone":"eu-west-1a"},"PrivateIpAddress":"10.0.1.5","PublicIpAddress":"54.1.2.3","LaunchTime":"2024-06-01T10:00:00+00:00","PlatformDetails":"Linux/UNIX","VpcId":"vpc-1","SubnetId":"subnet-1","Tags":[{"Key":"Name","Value":"api-1"},{"Key":"env","Value":"prod"}]}]},{"Instances":[{"InstanceId":"i-0fedcba9876543210","InstanceType":"m5.large","State":{"Name":"stopped"},"Placement":{"AvailabilityZone":"eu-west-1b"},"PrivateIpAddress":"10.0.2.9","LaunchTime":"2024-01-01T00:00:00+00:00","Platform":"windows"}]}]}`

func TestEC2SourceNormalizeAndFilterFixtures(t *testing.T) {
	list := NormalizeEC2Instances(ec2Value(t, ec2Describe))
	if len(list) != 2 {
		t.Fatal(list)
	}
	a, b := list[0], list[1]
	if a.InstanceID != "i-0abc123456789def0" || ec2Text(a.Name) != "api-1" || a.State != "running" || ec2Text(a.InstanceType) != "t3.medium" || ec2Text(a.AZ) != "eu-west-1a" || ec2Text(a.PublicIP) != "54.1.2.3" || ec2Text(a.Platform) != "Linux/UNIX" || a.Tags["env"] != "prod" || ec2Text(a.VPCID) != "vpc-1" || ec2Text(a.SubnetID) != "subnet-1" {
		t.Fatalf("full instance=%+v", a)
	}
	if b.Name != nil || b.PublicIP != nil || ec2Text(b.Platform) != "windows" {
		t.Fatalf("optional instance=%+v", b)
	}
	wire := ec2JSON(t, a)
	if wire["type"] != "t3.medium" || wire["instance_type"] != nil {
		t.Fatal(wire)
	}
	for _, query := range []string{"API", "10.0.1", "54.1", "T3", ""} {
		if !EC2MatchesQuery(a, query) {
			t.Fatal(query)
		}
	}
	if !EC2MatchesQuery(b, "m5") || EC2MatchesQuery(b, "api") || EC2MatchesQuery(a, "prod") || EC2MatchesQuery(a, " API ") {
		t.Fatal("source field/ASCII/no-trim filter drift")
	}
}
func TestEC2SourceMalformedShapesTagsAndJSONNulls(t *testing.T) {
	for _, v := range []any{nil, false, "x", []any{}, map[string]any{"InstanceId": 1}} {
		if got := NormalizeEC2Instance(v); got != nil {
			t.Fatalf("invalid row=%+v", got)
		}
	}
	a := NormalizeEC2Instance(ec2Value(t, `{"InstanceId":"","State":{"Name":false},"PlatformDetails":"","Platform":"fallback","Tags":[{"Key":"Name","Value":"first"},{"Key":"Name","Value":false},{"Key":"Name","Value":"last"},{"Key":"empty"},{"Value":"no key"},{"Key":null},3]}`))
	if a == nil || a.InstanceID != "" || a.State != "unknown" || ec2Text(a.Name) != "last" || ec2Text(a.Platform) != "" || !reflect.DeepEqual(a.Tags, map[string]string{"Name": "last", "empty": ""}) {
		t.Fatal(a)
	}
	minimal := NormalizeEC2Instance(ec2Value(t, `{"InstanceId":"raw"}`))
	wire := ec2JSON(t, minimal)
	if len(wire) != 12 || wire["name"] != nil || wire["type"] != nil || wire["tags"] == nil {
		t.Fatalf("null fields=%v", wire)
	}
	for _, v := range []any{nil, ec2Value(t, `{"Reservations":false}`), ec2Value(t, `{"Reservations":[null,{"Instances":{}},{"Instances":[false,{}]}]}`)} {
		got := NormalizeEC2Instances(v)
		if got == nil || len(got) != 0 {
			t.Fatalf("empty collection=%v", got)
		}
	}
	minimal.InstanceID = "İ-FIXTURE"
	if EC2MatchesQuery(*minimal, "i-") {
		t.Fatal("Unicode fold invented")
	}
	if !EC2MatchesQuery(*minimal, "İ-fixture") {
		t.Fatal("ASCII fold lost Unicode bytes")
	}
	detail := ec2JSON(t, EC2Detail{EC2Instance: *minimal, Raw: map[string]any{"exact": true}})
	if detail["instance"] != nil || detail["instance_id"] != "İ-FIXTURE" || detail["raw"] == nil {
		t.Fatal(detail)
	}
}
func TestEC2SourceStateChangeIDsAndPowerActions(t *testing.T) {
	v := ec2Value(t, `{"StoppingInstances":[{"PreviousState":{"Name":"running"},"CurrentState":{"Name":"stopping"}}]}`)
	s := NormalizeStateChange(v, "StoppingInstances")
	if s == nil || s.PreviousState != "running" || s.CurrentState != "stopping" || NormalizeStateChange(v, "StartingInstances") != nil {
		t.Fatal(s)
	}
	if NormalizeStateChange(ec2Value(t, `{"k":[{}, {"PreviousState":{"Name":"x"},"CurrentState":{"Name":"y"}}]}`), "k") != nil {
		t.Fatal("searched past invalid first change")
	}
	for _, id := range []string{"i-12345678", "i-0abc123456789def0", "i-ABCDEF012", "i-1234567890123456"} {
		if e := ValidateInstanceID(id); e != nil {
			t.Fatal(id, e)
		}
	}
	for _, id := range []string{"", "vol-123", "I-12345678", "i-1234567", "i-123456789012345678", "i-zzzzzzzz", "i-1234567é", " i-12345678"} {
		ec2Invalid(t, ValidateInstanceID(id), "invalid instance id '"+id+"'")
	}
	for _, name := range []string{"start", "stop", "reboot"} {
		a, ok := ParsePowerAction(name)
		if !ok || a.String() != name {
			t.Fatal(name, a, ok)
		}
	}
	for _, name := range []string{"START", " stop", "terminate", ""} {
		if _, ok := ParsePowerAction(name); ok {
			t.Fatal(name)
		}
	}
	if PowerStart.String() != "start" || PowerStop.String() != "stop" || PowerReboot.String() != "reboot" {
		t.Fatal("power variants")
	}
}

func TestEC2SourceEmptyWrappersAndNoInputMutation(t *testing.T) {
	if got := ec2JSON(t, EC2InstancesResp{})["instances"]; got == nil || len(got.([]any)) != 0 {
		t.Fatal(got)
	}
	wire := ec2JSON(t, EC2Detail{})
	if wire["tags"] == nil || len(wire["tags"].(map[string]any)) != 0 || wire["raw"] != nil || len(wire) != 13 {
		t.Fatal(wire)
	}
	input := ec2Value(t, `{"InstanceId":"id","State":{"Name":""},"Tags":[{"Key":"Name","Value":"original"},{"Key":"empty","Value":""}]}`)
	before, _ := json.Marshal(input)
	row := NormalizeEC2Instance(input)
	if row == nil || row.State != "" {
		t.Fatal(row)
	}
	row.Tags["Name"] = "changed"
	*row.Name = "changed"
	after, _ := json.Marshal(input)
	if string(before) != string(after) {
		t.Fatal("normalizer aliases input value")
	}
	// The final duplicate may intentionally clear the displayed Name.
	row = NormalizeEC2Instance(ec2Value(t, `{"InstanceId":"id","PlatformDetails":3,"Platform":"fallback","Tags":[{"Key":"Name","Value":"first"},{"Key":"Name"}]}`))
	if row.Name == nil || *row.Name != "" || ec2Text(row.Platform) != "fallback" {
		t.Fatal(row)
	}
}
