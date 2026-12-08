package aws

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"otto/internal/chronotime"
)

func ct(t *testing.T, s string) chronotime.Time {
	t.Helper()
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceExportCredentialShapeAndCacheSkew(t *testing.T) {
	c, exp := ParseExported(map[string]any{"Version": json.Number("1"), "AccessKeyId": "ASIA1", "SecretAccessKey": "sec", "SessionToken": "tok", "Expiration": "2026-10-03T10:00:00+00:00"})
	if c == nil || c.AccessKeyID != "ASIA1" || c.SessionToken == nil || *c.SessionToken != "tok" || exp == nil || exp.RFC3339() != "2026-10-03T10:00:00+00:00" {
		t.Fatal("export shape")
	}
	if c, exp := ParseExported(map[string]any{"AccessKeyId": "AKIA", "SecretAccessKey": "x"}); c == nil || c.SessionToken != nil || exp != nil {
		t.Fatal("long-lived shape")
	}
	if c, _ := ParseExported(map[string]any{"AccessKeyId": "A"}); c != nil {
		t.Fatal("missing secret accepted")
	}
	now := ct(t, "2026-10-03T09:00:00Z")
	tick := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	cache := NewCredentialCache(func() chronotime.Time { return now }, func() time.Time { return tick })
	cache.Put("id", "dev", *c, exp)
	if cache.Get("id", "dev") == nil || cache.Get("id", "other") != nil {
		t.Fatal("profile identity")
	}
	near := ct(t, "2026-10-03T09:03:00Z")
	cache.Put("id", "dev", *c, &near)
	if cache.Get("id", "dev") != nil || cache.ExpiresAt("id") == nil {
		t.Fatal("5-minute skew/stale expiry")
	}
	cache.Evict("id")
	if cache.ExpiresAt("id") != nil {
		t.Fatal("eviction")
	}
	cache.MarkFailed("id")
	if !cache.RecentlyFailed("id") {
		t.Fatal("failure backoff")
	}
	cache.Put("id", "dev", *c, nil)
	if cache.RecentlyFailed("id") || cache.Get("id", "dev") == nil {
		t.Fatal("success clears backoff")
	}
	tick = tick.Add(15 * time.Minute)
	if cache.Get("id", "dev") != nil {
		t.Fatal("no-expiry TTL edge")
	}
	cache.MarkFailed("id")
	tick = tick.Add(10 * time.Minute)
	if cache.RecentlyFailed("id") {
		t.Fatal("failure backoff edge")
	}
}
func TestSourceSSOTokensAndHardDeadlineMerge(t *testing.T) {
	dir := t.TempDir()
	for name, value := range map[string]string{"a.json": `{"startUrl":"https://corp.awsapps.com/start","accessToken":"x","expiresAt":"2026-10-03T12:00:00Z"}`, "b.json": `{"startUrl":"https://corp.awsapps.com/start/","accessToken":"y","expiresAt":"2026-10-03T14:00:00Z","refreshToken":"r"}`, "reg.json": `{"clientId":"c","expiresAt":"2027-01-01T00:00:00Z"}`, "junk.json": "nope"} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	tokens := ReadSSOTokens(dir)
	token, ok := tokens["https://corp.awsapps.com/start"]
	if !ok || token.ExpiresAt.RFC3339() != "2026-10-03T14:00:00+00:00" || !token.Refreshable || len(tokens) != 1 {
		t.Fatal(tokens)
	}
	first, second := ct(t, "2026-10-03T12:00:00Z"), ct(t, "2026-10-03T13:00:00Z")
	hard := CombineSession(&SSOToken{ExpiresAt: first}, &second)
	if hard == nil || hard.Source != "sso" || hard.Refreshable || !hard.ExpiresAt.Equal(first) {
		t.Fatal(hard)
	}
	soft := CombineSession(&SSOToken{ExpiresAt: first, Refreshable: true}, &second)
	if soft == nil || soft.Source != "credentials" || !soft.Refreshable || !soft.ExpiresAt.Equal(second) {
		t.Fatal(soft)
	}
	if CombineSession(nil, &second).Source != "credentials" || CombineSession(nil, nil) != nil {
		t.Fatal("merge shape")
	}
}

const discoveryConfig = `# comment
[default]
region=us-east-1
[profile dev-sso]
sso_session=corp
region=eu-west-1
[sso-session corp]
sso_start_url=https://corp.awsapps.com/start
[profile legacy-sso]
sso_start_url=https://legacy.awsapps.com/start
[profile admin]
role_arn=arn:aws:iam::123456789012:role/Admin
s3=
  max_concurrent_requests=20
  addressing_style=path
region=ap-southeast-2
[services my-services]
s3=
  endpoint_url=http://localhost:4566
`
const discoveryCredentials = `[default]
aws_access_key_id=AKIAIOSFODNN7EXAMPLE
aws_secret_access_key=private-fixture-secret
[keys-only]
aws_access_key_id=AKIAI44QH8DHBEXAMPLE
aws_secret_access_key=private-fixture-secret
aws_session_token=FQoGZXIvYXdzEBYaDDDDDDDDDDDDDDDD
region=us-west-2
`

func TestSourceINIAndProfileDiscoveryNeverReturnSecretMaterial(t *testing.T) {
	ini := ParseINI(discoveryConfig)
	if ini["default"]["region"] != "us-east-1" || ini["profile admin"]["s3.max_concurrent_requests"] != "20" || ini["profile admin"]["region"] != "ap-southeast-2" {
		t.Fatal(ini)
	}
	profiles := DiscoverFrom(ptr(discoveryConfig), ptr(discoveryCredentials))
	var names []string
	for _, p := range profiles {
		names = append(names, p.Name)
		if p.Name == "dev-sso" && (p.SSOSession == nil || *p.SSOSession != "corp" || p.SSOStartURL == nil || *p.SSOStartURL != "https://corp.awsapps.com/start") {
			t.Fatal(p)
		}
		if p.Name == "keys-only" && (p.Source != "credentials" || p.Region == nil || *p.Region != "us-west-2") {
			t.Fatal(p)
		}
	}
	if !reflect.DeepEqual(names, []string{"default", "admin", "dev-sso", "legacy-sso", "keys-only"}) {
		t.Fatal(names)
	}
	raw, e := json.Marshal(profiles)
	if e != nil || strings.Contains(string(raw), "AKIA") || strings.Contains(string(raw), "private-fixture-secret") || strings.Contains(string(raw), "FQoGZXIvYXdz") {
		t.Fatal("discovery leaked credentials")
	}
	if len(DiscoverFrom(nil, nil)) != 0 || len(DiscoverFiles(filepath.Join(t.TempDir(), "missing"), "/definitely-no-private-aws-credentials")) != 0 {
		t.Fatal("missing source files not empty")
	}
}
