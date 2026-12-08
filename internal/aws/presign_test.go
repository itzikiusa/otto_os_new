package aws

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

// AWS official S3 SigV4 query-auth worked example, 2013-05-24:
// https://docs.aws.amazon.com/AmazonS3/latest/developerguide/sigv4-query-string-auth.html
func TestS3QueryPresignMatchesAWSOracle(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2013-05-24T00:00:00Z")
	signed, e := SignS3URL(NativeTarget{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", Region: "us-east-1"}, "GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil, 86400, now)
	if e != nil {
		t.Fatal(e)
	}
	u, e := url.Parse(signed.URL)
	if e != nil {
		t.Fatal(e)
	}
	if got := u.Query().Get("X-Amz-Signature"); got != "aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404" {
		t.Fatal(got)
	}
	if signed.Method != "GET" || signed.Headers["host"] != "examplebucket.s3.amazonaws.com" {
		t.Fatal(signed)
	}
}
func TestS3QueryPresignBindsMethodTokenHeadersAndExactEscapedPath(t *testing.T) {
	now := time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)
	target := NativeTarget{AccessKeyID: "private", SecretAccessKey: "secret", SessionToken: ptr("session+/=token"), Region: "eu-west-1"}
	raw := "http://127.0.0.1:12345/root%2Fprefix/bucket/a//../%252F%20name?x=a%20b&x=second&empty="
	headers := map[string]string{"Content-Type": "text/csv", "x-amz-checksum-sha256": "checksum", "Content-Length": "3"}
	signed, e := SignS3URL(target, "PUT", raw, headers, 60, now)
	if e != nil {
		t.Fatal(e)
	}
	u, e := url.Parse(signed.URL)
	if e != nil {
		t.Fatal(e)
	}
	if u.EscapedPath() != "/root%2Fprefix/bucket/a//../%252F%20name" || u.Query().Get("X-Amz-Security-Token") != "session+/=token" || len(u.Query()["x"]) != 2 || signed.Headers["content-length"] != "3" {
		t.Fatal(signed)
	}
	get, e := SignS3URL(target, "GET", raw, headers, 60, now)
	if e != nil {
		t.Fatal(e)
	}
	u2, _ := url.Parse(get.URL)
	if u.Query().Get("X-Amz-Signature") == u2.Query().Get("X-Amz-Signature") {
		t.Fatal("GET/PUT share signature")
	}
	if _, e := SignS3URL(target, "DELETE", raw, nil, 60, now); e == nil {
		t.Fatal("unexpected operation")
	}
	if _, e := SignS3URL(target, "GET", raw+"&X-Amz-Signature=attacker", nil, 60, now); e == nil {
		t.Fatal("ambiguous existing signing query")
	}
	if strings.Contains(signed.String(), "session") || strings.Contains(signed.String(), "X-Amz-Signature") {
		t.Fatal("debug leaks presigned credential")
	}
}
func TestS3ServicePresignUsesConfiguredKeysAndCustomEndpoint(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private"), SessionToken: ptr("token"), EndpointURL: ptr("http://localhost:4566/prefix%2Fpart?existing=yes")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	signed, e := s.PresignURL(ctx, row, S3PresignOptions{Method: "PUT", Bucket: "private-bucket", Key: "a//../literal%2F name", ExpiresIn: 60, PathStyle: true})
	if e != nil {
		t.Fatal(e)
	}
	u, _ := url.Parse(signed.URL)
	if u.Host != "localhost:4566" || u.EscapedPath() != "/prefix%2Fpart/private-bucket/a//../literal%252F%20name" || u.Query().Get("existing") != "yes" || u.Query().Get("X-Amz-Security-Token") != "token" {
		t.Fatal(signed.URL)
	}
}
