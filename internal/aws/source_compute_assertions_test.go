package aws

import (
	"os"
	"otto/internal/aws/normalize"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Original source: crates/otto-aws/src/ec2.rs::instances_normalize; source case SHA256 b4211f087ad3bbf72082514b9810b683ef25547e56bcf3a1c3c7bbe11daf10fc.
func TestOriginalAWSCase033(t *testing.T) {
	list := normalize.NormalizeEC2Instances(originalAWSJSON(t, `{
      "Reservations": [
        {"ReservationId": "r-1", "Instances": [
          {"InstanceId": "i-0abc123456789def0", "InstanceType": "t3.medium",
           "State": {"Code": 16, "Name": "running"},
           "Placement": {"AvailabilityZone": "eu-west-1a"},
           "PrivateIpAddress": "10.0.1.5", "PublicIpAddress": "54.1.2.3",
           "LaunchTime": "2024-06-01T10:00:00+00:00", "PlatformDetails": "Linux/UNIX",
           "VpcId": "vpc-1", "SubnetId": "subnet-1",
           "Tags": [{"Key": "Name", "Value": "api-1"}, {"Key": "env", "Value": "prod"}]}
        ]},
        {"ReservationId": "r-2", "Instances": [
          {"InstanceId": "i-0fedcba9876543210", "InstanceType": "m5.large",
           "State": {"Code": 80, "Name": "stopped"}, "Placement": {"AvailabilityZone": "eu-west-1b"},
           "PrivateIpAddress": "10.0.2.9", "LaunchTime": "2024-01-01T00:00:00+00:00", "Platform": "windows"}
        ]}
      ]
    }`))

	// source-assert: 1
	if len(list) != 2 {
		t.Fatal("EC2 count")
	}
	a, b := list[0], list[1]

	// source-assert: 2
	if a.InstanceID != "i-0abc123456789def0" {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 3
	if a.Name == nil || *a.Name != "api-1" {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 4
	if a.State != "running" {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 5
	if a.InstanceType == nil || *a.InstanceType != "t3.medium" {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 6
	if a.AZ == nil || *a.AZ != "eu-west-1a" {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 7
	if a.PublicIP == nil || *a.PublicIP != "54.1.2.3" {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 8
	if a.Platform == nil || *a.Platform != "Linux/UNIX" {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 9
	if a.Tags["env"] != "prod" {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 10
	if b.Name != nil || b.PublicIP != nil {
		t.Fatal("EC2 normalized field")
	}

	// source-assert: 11
	if b.Platform == nil || *b.Platform != "windows" {
		t.Fatal("EC2 normalized field")
	}
	j := originalAWSWire(t, a)

	// source-assert: 12
	if j["type"] != "t3.medium" {
		t.Fatal("wire type")
	}
	_, has := j["instance_type"]

	// source-assert: 13
	if has {
		t.Fatal("wire instance_type must be absent")
	}

}

// Original source: crates/otto-aws/src/ec2.rs::query_filter; source case SHA256 5578890b41ffd7e61926de836db4850601c8b7041dbf1abe04f37d96c9d6d7ce.
func TestOriginalAWSCase034(t *testing.T) {
	list := normalize.NormalizeEC2Instances(originalAWSJSON(t, `{
      "Reservations": [
        {"ReservationId": "r-1", "Instances": [
          {"InstanceId": "i-0abc123456789def0", "InstanceType": "t3.medium",
           "State": {"Code": 16, "Name": "running"},
           "Placement": {"AvailabilityZone": "eu-west-1a"},
           "PrivateIpAddress": "10.0.1.5", "PublicIpAddress": "54.1.2.3",
           "LaunchTime": "2024-06-01T10:00:00+00:00", "PlatformDetails": "Linux/UNIX",
           "VpcId": "vpc-1", "SubnetId": "subnet-1",
           "Tags": [{"Key": "Name", "Value": "api-1"}, {"Key": "env", "Value": "prod"}]}
        ]},
        {"ReservationId": "r-2", "Instances": [
          {"InstanceId": "i-0fedcba9876543210", "InstanceType": "m5.large",
           "State": {"Code": 80, "Name": "stopped"}, "Placement": {"AvailabilityZone": "eu-west-1b"},
           "PrivateIpAddress": "10.0.2.9", "LaunchTime": "2024-01-01T00:00:00+00:00", "Platform": "windows"}
        ]}
      ]
    }`))

	// source-assert: 1
	if !normalize.EC2MatchesQuery(list[0], "API") {
		t.Fatal("EC2 query")
	}

	// source-assert: 2
	if !normalize.EC2MatchesQuery(list[0], "10.0.1") {
		t.Fatal("EC2 query")
	}

	// source-assert: 3
	if !normalize.EC2MatchesQuery(list[1], "m5") {
		t.Fatal("EC2 query")
	}

	// source-assert: 4
	if normalize.EC2MatchesQuery(list[1], "api") {
		t.Fatal("EC2 query")
	}

}

// Original source: crates/otto-aws/src/ec2.rs::state_change_normalize; source case SHA256 e0f66e8492ac9178cc2f0d3ba29e56069e9f8eb5f009709a1aa4656ec2dd363e.
func TestOriginalAWSCase035(t *testing.T) {
	v := originalAWSJSON(t, `{"StoppingInstances": [{"CurrentState": {"Code": 64, "Name": "stopping"}, "InstanceId": "i-0abc123456789def0", "PreviousState": {"Code": 16, "Name": "running"}}]}`)
	sc := normalize.NormalizeStateChange(v, "StoppingInstances")

	// source-assert: 1
	if sc == nil || sc.PreviousState != "running" {
		t.Fatal("previous state")
	}

	// source-assert: 2
	if sc == nil || sc.CurrentState != "stopping" {
		t.Fatal("current state")
	}

	// source-assert: 3
	if normalize.NormalizeStateChange(v, "StartingInstances") != nil {
		t.Fatal("missing state change wrapper")
	}

}

// Original source: crates/otto-aws/src/ec2.rs::instance_id_validation; source case SHA256 62dbf75c869716412fc7974eb3cd32786017eef13bd8427361acca302ee890c4.
func TestOriginalAWSCase036(t *testing.T) {

	// source-assert: 1
	if normalize.ValidateInstanceID("i-0abc123456789def0") != nil {
		t.Fatal("EC2 instance ID")
	}

	// source-assert: 2
	if normalize.ValidateInstanceID("i-12345678") != nil {
		t.Fatal("EC2 instance ID")
	}

	// source-assert: 3
	if normalize.ValidateInstanceID("vol-123") == nil {
		t.Fatal("EC2 instance ID")
	}

	// source-assert: 4
	if normalize.ValidateInstanceID("i-zzzz") == nil {
		t.Fatal("EC2 instance ID")
	}

}

// Original source: crates/otto-aws/src/eks.rs::generated_kubeconfig_must_name_an_allowed_plugin; source case SHA256 e82c613381964cd63cd506a32b9f9ce55b520725ab3628971b75e2cc59634d09.
func TestOriginalAWSCase037(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.yaml")
	kc := func(cmd string) string {
		return "apiVersion: v1\nkind: Config\ncontexts:\n- name: prod\n  context: {cluster: c, user: u}\nusers:\n- name: u\n  user:\n    exec:\n      command: " + cmd + "\n      args: [eks, get-token]\n"
	}
	if e := os.WriteFile(path, []byte(kc("aws")), 0600); e != nil {
		t.Fatal(e)
	}

	// source-assert: 1
	if CheckGeneratedKubeconfig(path, "prod") != nil {
		t.Fatal("valid generated plugin")
	}
	if e := os.WriteFile(path, []byte(kc("/bin/bash")), 0600); e != nil {
		t.Fatal(e)
	}
	e := CheckGeneratedKubeconfig(path, "prod")

	// source-assert: 2
	if e == nil || !strings.Contains(e.Error(), "/bin/bash") {
		t.Fatal("unsafe generated plugin diagnostic")
	}

}

// Original source: crates/otto-aws/src/eks.rs::cluster_and_nodegroup_normalize; source case SHA256 0f09a1fdbf69862d0848c44b5cfbc612c47c3b1729b2566b98b47ccde0e4b7ba.
func TestOriginalAWSCase038(t *testing.T) {
	l := originalAWSJSON(t, `{"clusters":["prod-eu","staging"]}`)

	// source-assert: 1
	if !reflect.DeepEqual(normalize.ClusterNames(l), []string{"prod-eu", "staging"}) {
		t.Fatal("EKS cluster names")
	}
	c := normalize.NormalizeEKSCluster(originalAWSJSON(t, `{"cluster": {"name": "prod-eu", "arn": "arn:aws:eks:eu-west-1:123456789012:cluster/prod-eu", "createdAt": "2023-02-01T10:00:00+00:00", "version": "1.29", "endpoint": "https://ABC.gr7.eu-west-1.eks.amazonaws.com", "status": "ACTIVE", "certificateAuthority": {"data": "LS0t"}}}`))

	// source-assert: 2
	if c == nil || c.Name != "prod-eu" {
		t.Fatal("EKS cluster field")
	}

	// source-assert: 3
	if c.Version == nil || *c.Version != "1.29" {
		t.Fatal("EKS cluster field")
	}

	// source-assert: 4
	if c.Status != "ACTIVE" {
		t.Fatal("EKS cluster field")
	}
	g := normalize.NormalizeNodegroup(originalAWSJSON(t, `{"nodegroup": {"nodegroupName": "workers", "status": "ACTIVE", "scalingConfig": {"minSize": 1, "maxSize": 5, "desiredSize": 3}, "instanceTypes": ["m5.large"], "amiType": "AL2_x86_64"}}`))

	// source-assert: 5
	if g == nil || g.Name != "workers" {
		t.Fatal("nodegroup field")
	}

	// source-assert: 6
	if g.Min == nil || *g.Min != 1 || g.Max == nil || *g.Max != 5 || g.Desired == nil || *g.Desired != 3 {
		t.Fatal("nodegroup field")
	}

	// source-assert: 7
	if !reflect.DeepEqual(g.InstanceTypes, []string{"m5.large"}) {
		t.Fatal("nodegroup field")
	}

	// source-assert: 8
	if g.AMIType == nil || *g.AMIType != "AL2_x86_64" {
		t.Fatal("nodegroup field")
	}

}

// Original source: crates/otto-aws/src/eks.rs::cluster_name_validation; source case SHA256 995a8a0343f8197e4da503fe5fd7dd8949221f0cd8eeecc6bb966ff42acbc4a5.
func TestOriginalAWSCase039(t *testing.T) {

	// source-assert: 1
	if normalize.ValidateClusterName("prod-eu_1") != nil {
		t.Fatal("valid EKS name")
	}

	// source-assert: 2
	if normalize.ValidateClusterName("bad name") == nil {
		t.Fatal("invalid EKS name")
	}

	// source-assert: 3
	if normalize.ValidateClusterName("") == nil {
		t.Fatal("empty EKS name")
	}

}

// Original source: crates/otto-aws/src/rds.rs::instances_normalize; source case SHA256 60561ac33abef19a47fa1b2b00b2356fb1687a9a6ebc01364f7bbfe4b320dbb2.
func TestOriginalAWSCase064(t *testing.T) {
	list := normalize.NormalizeRDSInstances(originalAWSJSON(t, `{
      "DBInstances": [
        {"DBInstanceIdentifier": "orders-db", "DBInstanceClass": "db.r6g.large", "Engine": "postgres",
         "DBInstanceStatus": "available", "MasterUsername": "app", "DBName": "orders",
         "Endpoint": {"Address": "orders-db.abc.eu-west-1.rds.amazonaws.com", "Port": 5432, "HostedZoneId": "Z1"},
         "AllocatedStorage": 100, "InstanceCreateTime": "2024-01-10T08:00:00+00:00",
         "AvailabilityZone": "eu-west-1a", "MultiAZ": true, "EngineVersion": "15.4",
         "PubliclyAccessible": false, "StorageType": "gp3",
         "TagList": [{"Key": "env", "Value": "prod"}, {"Key": "team", "Value": "payments"}]},
        {"DBInstanceIdentifier": "scratch", "Engine": "mysql", "DBInstanceStatus": "stopped"}
      ]
    }`))

	// source-assert: 1
	if len(list) != 2 {
		t.Fatal("RDS count")
	}
	a, b := list[0], list[1]

	// source-assert: 2
	if a.Identifier != "orders-db" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 3
	if a.Engine == nil || *a.Engine != "postgres" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 4
	if a.EngineVersion == nil || *a.EngineVersion != "15.4" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 5
	if a.Class == nil || *a.Class != "db.r6g.large" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 6
	if a.Status != "available" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 7
	if a.AZ == nil || *a.AZ != "eu-west-1a" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 8
	if !a.MultiAZ {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 9
	if a.StorageGB == nil || *a.StorageGB != 100 {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 10
	if a.StorageType == nil || *a.StorageType != "gp3" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 11
	if a.Endpoint == nil || *a.Endpoint != "orders-db.abc.eu-west-1.rds.amazonaws.com" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 12
	if a.Port == nil || *a.Port != 5432 {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 13
	if a.DBName == nil || *a.DBName != "orders" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 14
	if a.PubliclyAccessible {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 15
	if a.Tags["team"] != "payments" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 16
	if b.Status != "stopped" {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 17
	if b.Endpoint != nil || b.Port != nil || b.StorageGB != nil {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 18
	if b.MultiAZ {
		t.Fatal("RDS normalized field")
	}

	// source-assert: 19
	if len(normalize.NormalizeRDSInstances(nil)) != 0 {
		t.Fatal("RDS normalized field")
	}

}

// Original source: crates/otto-aws/src/rds.rs::query_filter_and_identifier_validation; source case SHA256 576304177d41b655f8607a003fb053ab2d1cb204d37d8119909155ab4704e6b0.
func TestOriginalAWSCase065(t *testing.T) {
	list := normalize.NormalizeRDSInstances(originalAWSJSON(t, `{
      "DBInstances": [
        {"DBInstanceIdentifier": "orders-db", "DBInstanceClass": "db.r6g.large", "Engine": "postgres",
         "DBInstanceStatus": "available", "MasterUsername": "app", "DBName": "orders",
         "Endpoint": {"Address": "orders-db.abc.eu-west-1.rds.amazonaws.com", "Port": 5432, "HostedZoneId": "Z1"},
         "AllocatedStorage": 100, "InstanceCreateTime": "2024-01-10T08:00:00+00:00",
         "AvailabilityZone": "eu-west-1a", "MultiAZ": true, "EngineVersion": "15.4",
         "PubliclyAccessible": false, "StorageType": "gp3",
         "TagList": [{"Key": "env", "Value": "prod"}, {"Key": "team", "Value": "payments"}]},
        {"DBInstanceIdentifier": "scratch", "Engine": "mysql", "DBInstanceStatus": "stopped"}
      ]
    }`))

	// source-assert: 1
	if !normalize.RDSMatchesQuery(list[0], "POSTGRES") {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 2
	if !normalize.RDSMatchesQuery(list[0], "r6g") {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 3
	if !normalize.RDSMatchesQuery(list[0], "rds.amazonaws") {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 4
	if normalize.RDSMatchesQuery(list[1], "orders") {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 5
	if normalize.ValidateRDSIdentifier("orders-db") != nil {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 6
	if normalize.ValidateRDSIdentifier("a") != nil {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 7
	if normalize.ValidateRDSIdentifier("1abc") == nil {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 8
	if normalize.ValidateRDSIdentifier("bad_name") == nil {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 9
	if normalize.ValidateRDSIdentifier("") == nil {
		t.Fatal("RDS query/identifier")
	}

	// source-assert: 10
	if normalize.ValidateRDSIdentifier(strings.Repeat("x", 64)) == nil {
		t.Fatal("RDS query/identifier")
	}

}
