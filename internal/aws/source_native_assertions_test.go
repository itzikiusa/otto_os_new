package aws

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/aws/normalize"
	"otto/internal/core"
	"strings"
	"testing"
)

// Original source: crates/otto-aws/src/native.rs::target_needs_static_keys_a_standard_endpoint_and_a_sane_region; source case SHA256 c7d52caf46deb9cb429f99e9fc1749180b689ab5b287200f6af93a4a3271486c.
func TestOriginalAWSCase057(t *testing.T) {
	keys := [][2]string{{"AWS_REGION", "eu-west-1"}, {"AWS_ACCESS_KEY_ID", "AKIDEXAMPLE"}, {"AWS_SECRET_ACCESS_KEY", "s"}}
	target := NativeTargetFromEnv(NativeAWS, "", keys)

	// source-assert: 1
	if target == nil || target.Region != "eu-west-1" {
		t.Fatal("native region")
	}

	// source-assert: 2
	if target == nil || target.SessionToken != nil {
		t.Fatal("absent native token")
	}

	// source-assert: 3
	if NativeTargetFromEnv(NativeOff, "", keys) != nil {
		t.Fatal("native off")
	}

	// source-assert: 4
	if NativeTargetFromEnv(NativeAWS, "", [][2]string{{"AWS_REGION", "eu-west-1"}, {"AWS_PROFILE", "dev"}}) != nil {
		t.Fatal("unresolved profile must use CLI")
	}
	env := append(append([][2]string{}, keys...), [2]string{"AWS_ENDPOINT_URL", "http://localhost:4566"})

	// source-assert: 5
	if NativeTargetFromEnv(NativeAWS, "", env) != nil {
		t.Fatal("custom endpoint must use CLI")
	}
	env = append([][2]string{}, keys...)
	env[0][1] = "eu-west-1.evil.com/"

	// source-assert: 6
	if NativeTargetFromEnv(NativeAWS, "", env) != nil {
		t.Fatal("host-injecting region")
	}

	// source-assert: 7
	if HostFor("logs", "cn-north-1") != "logs.cn-north-1.amazonaws.com.cn" {
		t.Fatal("China service host")
	}

}

// Original source: crates/otto-aws/src/native.rs::ec2_xml_becomes_the_cli_shape; source case SHA256 38e9f5fd74faaebdfe663c55c5e1d1e75f6731d3ce3650ae6d77fb5ca1e5b9d7.
func TestOriginalAWSCase058(t *testing.T) {
	var doc xmlNode
	if e := xml.Unmarshal([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
  <reservationSet><item><instancesSet><item>
    <instanceId>i-0abc1234</instanceId><instanceType>t3.micro</instanceType>
    <instanceState><code>16</code><name>running</name></instanceState>
    <placement><availabilityZone>eu-west-1a</availabilityZone></placement>
    <privateIpAddress>10.0.0.5</privateIpAddress><ipAddress>3.3.3.3</ipAddress>
    <launchTime>2024-01-02T03:04:05.000Z</launchTime><vpcId>vpc-1</vpcId>
    <tagSet><item><key>Name</key><value>web</value></item></tagSet>
  </item></instancesSet></item></reservationSet>
</DescribeInstancesResponse>`), &doc); e != nil {
		t.Fatal(e)
	}
	rs := xmlItems(doc.child("reservationSet"))
	instances := xmlItems(rs[0].child("instancesSet"))
	v := map[string]any{"Reservations": []any{map[string]any{"Instances": []any{xmlInstance(instances[0])}}}}
	got := normalize.NormalizeEC2Instances(v)

	// source-assert: 1
	if len(got) != 1 {
		t.Fatal("native XML normalized field")
	}

	// source-assert: 2
	if got[0].InstanceID != "i-0abc1234" {
		t.Fatal("native XML normalized field")
	}

	// source-assert: 3
	if got[0].Name == nil || *got[0].Name != "web" {
		t.Fatal("native XML normalized field")
	}

	// source-assert: 4
	if got[0].State != "running" {
		t.Fatal("native XML normalized field")
	}

	// source-assert: 5
	if got[0].AZ == nil || *got[0].AZ != "eu-west-1a" {
		t.Fatal("native XML normalized field")
	}

	// source-assert: 6
	if got[0].PublicIP == nil || *got[0].PublicIP != "3.3.3.3" {
		t.Fatal("native XML normalized field")
	}

}

// Original source: crates/otto-aws/src/native.rs::api_errors_classify_like_the_cli; source case SHA256 5d026f524e8b43b1696c0e550193faca0378cabd8c5c5b8dd3dc9c8990b3a9cd.
func TestOriginalAWSCase059(t *testing.T) {
	var typed core.Error
	e := NativeAPIError(400, "com.amazonaws#ExpiredTokenException", "expired", "FilterLogEvents")

	// source-assert: 1
	if !errors.As(e, &typed) || typed.Kind != core.Invalid || !strings.HasPrefix(typed.Detail, "login required:") {
		t.Fatal("native expiry diagnostic")
	}
	typed = core.Error{}
	e = NativeAPIError(403, "UnauthorizedOperation", "no", "DescribeInstances")

	// source-assert: 2
	if !errors.As(e, &typed) || typed.Kind != core.Forbidden {
		t.Fatal("native denial classification")
	}
	typed = core.Error{}
	e = NativeAPIError(400, "ResourceNotFoundException", "The specified log group does not exist.", "FilterLogEvents")

	// source-assert: 3
	if !errors.As(e, &typed) || typed.Kind != core.Invalid || !strings.Contains(typed.Detail, "ResourceNotFoundException") {
		t.Fatal("native resource error retained")
	}

}

// Original source: crates/otto-aws/src/native.rs::transport_failures_fall_back_to_the_cli; source case SHA256 334e30abd8df035d2533cbdcf48f29cc6986a013f90c0d95ab51f785c69f96b2.
func TestOriginalAWSCase060(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("1")) }))
	defer server.Close()
	client := NewNativeClient(NativeOptions{Endpoint: server.URL})
	target := NativeTarget{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "s", Region: "eu-west-1", Endpoint: server.URL}
	value, err := client.JSONCall(context.Background(), target, "logs", "Logs_20140328", "FilterLogEvents", map[string]any{})
	// source-assert: 1
	if err != nil || NativeFallback(err) || value != json.Number("1") {
		t.Fatal("native success result must survive without fallback", value, err)
	}

	// source-assert: 2
	if !NativeFallback(core.Error{Kind: core.Upstream, Detail: "native transport: logs: tls"}) {
		t.Fatal("native transport fallback")
	}

	// source-assert: 3
	if NativeFallback(core.Error{Kind: core.Forbidden, Detail: "denied"}) {
		t.Fatal("denial incorrectly fell back")
	}

	// source-assert: 4
	if NativeFallback(core.Error{Kind: core.Upstream, Detail: "Throttling"}) {
		t.Fatal("API throttling incorrectly fell back")
	}

}

// Original source: crates/otto-aws/src/native.rs::form_encoding_is_rfc3986; source case SHA256 03b8997d40aac2d86135913cf24541960a3d23acc0ca18a041da0b6f2395f5cd.
func TestOriginalAWSCase061(t *testing.T) {

	// source-assert: 1
	if FormEncode("a b/c=d") != "a%20b%2Fc%3Dd" {
		t.Fatal("RFC3986 form escaping")
	}

	// source-assert: 2
	if FormEncode("Filter.1.Value.1") != "Filter.1.Value.1" {
		t.Fatal("form dots")
	}

}
