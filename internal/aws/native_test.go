package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceNativeSigV4TargetAndClassification(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2015-08-30T12:36:00Z")
	got := Authorization("GET", "/", [][2]string{{"Host", "example.amazonaws.com"}, {"X-Amz-Date", "20150830T123600Z"}}, nil, "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "us-east-1", "service", now)
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got != want {
		t.Fatal(got)
	}
	env := [][2]string{{"AWS_REGION", "eu-west-1"}, {"AWS_ACCESS_KEY_ID", "private-key"}, {"AWS_SECRET_ACCESS_KEY", "private-secret"}}
	target := NativeTargetFromEnv(NativeAWS, "", env)
	if target == nil || target.Region != "eu-west-1" {
		t.Fatal(target)
	}
	if strings.Contains(fmt.Sprintf("%+v", target), "private") {
		t.Fatal("target debug leaks secret")
	}
	for _, mode := range []NativeMode{NativeOff} {
		if NativeTargetFromEnv(mode, "", env) != nil {
			t.Fatal(mode)
		}
	}
	for _, extra := range [][2]string{{"AWS_ENDPOINT_URL", "http://localhost"}, {"AWS_CA_BUNDLE", "private.pem"}, {"AWS_REGION", "us-iso-east-1"}, {"AWS_REGION", "eu-west-1.evil/"}, {"AWS_SECRET_ACCESS_KEY", ""}} {
		copyEnv := append(append([][2]string{}, env...), extra)
		if NativeTargetFromEnv(NativeAWS, "", copyEnv) != nil {
			t.Fatal(extra)
		}
	}
	if HostFor("logs", "cn-north-1") != "logs.cn-north-1.amazonaws.com.cn" || FormEncode("a b/c=d") != "a%20b%2Fc%3Dd" {
		t.Fatal("host/form mapping")
	}
	for _, tc := range []struct {
		code string
		kind core.Kind
	}{{"com.amazonaws#ExpiredTokenException", core.Invalid}, {"UnauthorizedOperation", core.Forbidden}, {"ResourceNotFoundException", core.Invalid}} {
		var e core.Error
		if !errors.As(NativeAPIError(400, tc.code, "message", "FilterLogEvents"), &e) || e.Kind != tc.kind {
			t.Fatal(e)
		}
	}
	if _, ok := NativeToken("cli-token"); ok {
		t.Fatal("foreign token")
	}
	if got, ok := NativeToken("n1:raw"); !ok || got != "raw" {
		t.Fatal(got, ok)
	}
}
func TestSourceNativeJSONPaginationSignatureAndTransportBackoff(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if r.Host != "logs.eu-west-1.amazonaws.com" || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=fixture/") || r.Header.Get("X-Amz-Security-Token") != "token" {
			t.Error("unsigned or wrong host", r.Host, r.Header)
		}
		var in map[string]any
		if e := json.NewDecoder(r.Body).Decode(&in); e != nil {
			t.Error(e)
		}
		if n == 1 {
			io.WriteString(w, `{"events":[],"nextToken":"one"}`)
		} else {
			if in["nextToken"] != "one" {
				t.Error(in)
			}
			io.WriteString(w, `{"events":[{"message":"a"},{"message":"b"}],"nextToken":"two"}`)
		}
	}))
	defer server.Close()
	c := NewNativeClient(NativeOptions{Endpoint: server.URL})
	target := NativeTarget{AccessKeyID: "fixture", SecretAccessKey: "secret", SessionToken: ptr("token"), Region: "eu-west-1", Endpoint: server.URL}
	v, e := c.FilterLogEvents(context.Background(), target, map[string]any{"logGroupName": "private"}, 1)
	if e != nil {
		t.Fatal(e)
	}
	m := v.(map[string]any)
	if len(m["events"].([]any)) != 1 || m["NextToken"] != "n1:two" || requests.Load() != 2 {
		t.Fatal(v, requests.Load())
	}
	var bad atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { bad.Add(1); io.WriteString(w, "<html>proxy</html>") }))
	defer proxy.Close()
	target.Endpoint = proxy.URL
	for range 2 {
		_, e := c.JSONCall(context.Background(), target, "logs", "Logs_20140328", "FilterLogEvents", map[string]any{})
		if !NativeFallback(e) {
			t.Fatal(e)
		}
	}
	if bad.Load() != 1 {
		t.Fatal("transport backoff absent", bad.Load())
	}
}
func TestSourceNativeEC2XMLPagesAndAPIErrors(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := count.Add(1)
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		if !strings.Contains(body, "Action=DescribeInstances") || !strings.Contains(body, "Filter.1.Value.1=running") {
			t.Error(body)
		}
		next := ""
		if n == 1 {
			next = "<nextToken>a/b</nextToken>"
		} else if !strings.Contains(body, "NextToken=a%2Fb") {
			t.Error(body)
		}
		fmt.Fprintf(w, `<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><reservationSet><item><instancesSet><item><instanceId>i-0abc1234</instanceId><instanceState><name>running</name></instanceState><placement><availabilityZone>eu-west-1a</availabilityZone></placement><tagSet><item><key>Name</key><value>web</value></item></tagSet></item></instancesSet></item></reservationSet>%s</DescribeInstancesResponse>`, next)
	}))
	defer server.Close()
	c := NewNativeClient(NativeOptions{})
	v, e := c.DescribeInstances(context.Background(), NativeTarget{AccessKeyID: "fixture", SecretAccessKey: "secret", Region: "eu-west-1", Endpoint: server.URL}, ptr("running"), nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(v.(map[string]any)["Reservations"].([]any)) != 2 || count.Load() != 2 {
		t.Fatal(v, count.Load())
	}
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `{"__type":"UnauthorizedOperation","message":"denied"}`)
	}))
	defer denied.Close()
	_, e = c.JSONCall(context.Background(), NativeTarget{Region: "eu-west-1", Endpoint: denied.URL}, "logs", "Logs_20140328", "GetQueryResults", nil)
	if e == nil || NativeFallback(e) {
		t.Fatal("API error fell back", e)
	}
}
