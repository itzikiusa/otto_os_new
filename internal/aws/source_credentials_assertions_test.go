package aws

import (
	"encoding/json"
	"os"
	"otto/internal/chronotime"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Original source: crates/otto-aws/src/creds.rs::parses_export_credentials_process_shape; source case SHA256 e5a0b064258cdad2fd542ab9fb5e9a1a586be31728eaf840ce9cc8d309d7077b.
func TestOriginalAWSCase026(t *testing.T) {
	c, exp := ParseExported(originalAWSJSON(t, `{"Version":1,"AccessKeyId":"ASIA1","SecretAccessKey":"sec","SessionToken":"tok","Expiration":"2026-10-03T10:00:00+00:00"}`))

	// source-assert: 1
	if c == nil || c.AccessKeyID != "ASIA1" {
		t.Fatal("exported credential shape")
	}

	// source-assert: 2
	if c == nil || c.SessionToken == nil || *c.SessionToken != "tok" {
		t.Fatal("exported credential shape")
	}

	// source-assert: 3
	if exp == nil || exp.RFC3339() != "2026-10-03T10:00:00+00:00" {
		t.Fatal("exported credential shape")
	}
	c, exp = ParseExported(originalAWSJSON(t, `{"AccessKeyId":"AKIA","SecretAccessKey":"x"}`))

	// source-assert: 4
	if c == nil || c.SessionToken != nil || exp != nil {
		t.Fatal("long-lived credential shape")
	}
	c, _ = ParseExported(originalAWSJSON(t, `{"AccessKeyId":"A"}`))

	// source-assert: 5
	if c != nil {
		t.Fatal("missing exported secret")
	}

}

// Original source: crates/otto-aws/src/creds.rs::cache_honours_expiry_skew_profile_and_eviction; source case SHA256 fe3297d083d4fdcea181140c1fd9f8c740a30ba740e2fb9028984ccabfea0cb5.
func TestOriginalAWSCase027(t *testing.T) {
	now := ct(t, "2026-10-03T09:00:00Z")
	cache := NewCredentialCache(func() chronotime.Time { return now }, time.Now)
	id := "private-fixture-id"
	hour, e := now.CheckedAdd(chronotime.DeltaFromDuration(time.Hour))
	if e != nil {
		t.Fatal(e)
	}
	cache.Put(id, "dev", StaticCreds{AccessKeyID: "A", SecretAccessKey: "s"}, &hour)

	// source-assert: 1
	if cache.Get(id, "dev") == nil || cache.Get(id, "dev").AccessKeyID != "A" {
		t.Fatal("fresh cached key")
	}

	// source-assert: 2
	if cache.Get(id, "other") != nil {
		t.Fatal("renamed profile cache")
	}
	near, e := now.CheckedAdd(chronotime.DeltaFromDuration(3 * time.Minute))
	if e != nil {
		t.Fatal(e)
	}
	cache.Put(id, "dev", StaticCreds{AccessKeyID: "B", SecretAccessKey: "s"}, &near)

	// source-assert: 3
	if cache.Get(id, "dev") != nil {
		t.Fatal("refresh skew")
	}

	// source-assert: 4
	if cache.ExpiresAt(id) == nil {
		t.Fatal("stale credential deadline")
	}
	cache.Evict(id)

	// source-assert: 5
	if cache.ExpiresAt(id) != nil {
		t.Fatal("evicted expiry")
	}
	cache.MarkFailed(id)

	// source-assert: 6
	if !cache.RecentlyFailed(id) {
		t.Fatal("backoff missing")
	}
	cache.Put(id, "dev", StaticCreds{AccessKeyID: "C", SecretAccessKey: "s"}, nil)

	// source-assert: 7
	if cache.RecentlyFailed(id) {
		t.Fatal("successful cache leaves backoff")
	}

	// source-assert: 8
	if cache.Get(id, "dev") == nil {
		t.Fatal("no-expiry fresh TTL")
	}
	cache.Evict(id)
}

// Original source: crates/otto-aws/src/creds.rs::reads_the_sso_token_cache; source case SHA256 441f747430482e94809c7e0bf5143a9ad02eae09399b12ef5ff6b2eeba57d2da.
func TestOriginalAWSCase028(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"startUrl":"https://corp.awsapps.com/start","region":"us-east-1","accessToken":"x","expiresAt":"2026-10-03T12:00:00Z"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "b.json"), []byte(`{"startUrl":"https://corp.awsapps.com/start/","accessToken":"y","expiresAt":"2026-10-03T14:00:00Z","refreshToken":"r"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "reg.json"), []byte(`{"clientId":"c","expiresAt":"2027-01-01T00:00:00Z"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "junk.json"), []byte("nope"), 0600); e != nil {
		t.Fatal(e)
	}
	tokens := ReadSSOTokens(dir)
	token, ok := tokens["https://corp.awsapps.com/start"]

	// source-assert: 1
	if !ok || token.ExpiresAt.RFC3339() != "2026-10-03T14:00:00+00:00" {
		t.Fatal("latest SSO expiry")
	}

	// source-assert: 2
	if !ok || !token.Refreshable {
		t.Fatal("SSO refreshability")
	}
	_, other := tokens["https://other.awsapps.com/start"]

	// source-assert: 3
	if other {
		t.Fatal("foreign SSO URL")
	}

}

// Original source: crates/otto-aws/src/creds.rs::combine_prefers_the_hard_sso_deadline; source case SHA256 be087b077baac14525bc666e66bfb231609819a5bc8911f908ba9422b5c40193.
func TestOriginalAWSCase029(t *testing.T) {
	t1 := ct(t, "2026-10-03T12:00:00Z")
	t2, e := t1.CheckedAdd(chronotime.DeltaFromDuration(time.Hour))
	if e != nil {
		t.Fatal(e)
	}
	hard := CombineSession(&SSOToken{ExpiresAt: t1, Refreshable: false}, &t2)

	// source-assert: 1
	if hard == nil || hard.Source != "sso" || hard.Refreshable || !hard.ExpiresAt.Equal(t1) {
		t.Fatal("hard SSO deadline")
	}
	soft := CombineSession(&SSOToken{ExpiresAt: t1, Refreshable: true}, &t2)

	// source-assert: 2
	if soft == nil || soft.Source != "credentials" || !soft.Refreshable || !soft.ExpiresAt.Equal(t2) {
		t.Fatal("soft credential deadline")
	}
	only := CombineSession(nil, &t2)

	// source-assert: 3
	if only == nil || only.Source != "credentials" {
		t.Fatal("credential-only deadline")
	}

	// source-assert: 4
	if CombineSession(nil, nil) != nil {
		t.Fatal("absent deadlines")
	}

}

const originalAWSDiscoveryConfig = `
# comment
[default]
region = us-east-1
output = json

[profile dev-sso]
sso_session = corp
sso_account_id = 111122223333
sso_role_name = Developer
region = eu-west-1

[sso-session corp]
sso_start_url = https://corp.awsapps.com/start
sso_region = us-east-1
sso_registration_scopes = sso:account:access

[profile legacy-sso]
sso_start_url = https://legacy.awsapps.com/start
sso_region = us-east-1

[profile admin]
role_arn = arn:aws:iam::123456789012:role/Admin
source_profile = default
s3 =
  max_concurrent_requests = 20
  addressing_style = path
region = ap-southeast-2

[services my-services]
s3 =
  endpoint_url = http://localhost:4566
`
const originalAWSDiscoveryCredentials = `
[default]
aws_access_key_id = AKIAIOSFODNN7EXAMPLE
aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY

[keys-only]
aws_access_key_id = AKIAI44QH8DHBEXAMPLE
aws_secret_access_key = je7MtGbClwBF/2Zp9Utk/h3yCo8nvbEXAMPLEKEY
aws_session_token = FQoGZXIvYXdzEBYaDDDDDDDDDDDDDDDD
region = us-west-2
`

// Original source: crates/otto-aws/src/discover.rs::parses_sections_keys_and_nested_blocks; source case SHA256 6b0fc6b536767d4c06fc63890340cb085b71955cd964c053c5ec7aeaee64f662.
func TestOriginalAWSCase030(t *testing.T) {
	ini := ParseINI(originalAWSDiscoveryConfig)

	// source-assert: 1
	if ini["default"]["region"] != "us-east-1" {
		t.Fatal("INI section/nested key")
	}

	// source-assert: 2
	if ini["profile admin"]["s3.max_concurrent_requests"] != "20" {
		t.Fatal("INI section/nested key")
	}

	// source-assert: 3
	if ini["profile admin"]["region"] != "ap-southeast-2" {
		t.Fatal("INI section/nested key")
	}

	// source-assert: 4
	if ini["sso-session corp"]["sso_start_url"] != "https://corp.awsapps.com/start" {
		t.Fatal("INI section/nested key")
	}

}

// Original source: crates/otto-aws/src/discover.rs::discovers_profiles_with_metadata_and_never_secrets; source case SHA256 ddba3596ddb0c0990019d6340eda774406e88d4dca5fdd28906668e865887b22.
func TestOriginalAWSCase031(t *testing.T) {
	profiles := DiscoverFrom(ptr(originalAWSDiscoveryConfig), ptr(originalAWSDiscoveryCredentials))
	names := []string{}
	for _, p := range profiles {
		names = append(names, p.Name)
	}

	// source-assert: 1
	if !reflect.DeepEqual(names, []string{"default", "admin", "dev-sso", "legacy-sso", "keys-only"}) {
		t.Fatal("ordered profile list")
	}
	find := func(name string) DiscoveredProfile {
		t.Helper()
		for _, p := range profiles {
			if p.Name == name {
				return p
			}
		}
		t.Fatal("missing profile", name)
		return DiscoveredProfile{}
	}
	dev := find("dev-sso")

	// source-assert: 2
	if dev.SSOSession == nil || *dev.SSOSession != "corp" {
		t.Fatal("SSO profile metadata")
	}

	// source-assert: 3
	if dev.SSOStartURL == nil || *dev.SSOStartURL != "https://corp.awsapps.com/start" {
		t.Fatal("SSO profile metadata")
	}

	// source-assert: 4
	if dev.Region == nil || *dev.Region != "eu-west-1" {
		t.Fatal("SSO profile metadata")
	}

	// source-assert: 5
	if dev.Source != "config" {
		t.Fatal("SSO profile metadata")
	}
	legacy := find("legacy-sso")

	// source-assert: 6
	if legacy.SSOStartURL == nil || *legacy.SSOStartURL != "https://legacy.awsapps.com/start" {
		t.Fatal("legacy SSO URL")
	}

	// source-assert: 7
	if legacy.SSOSession != nil {
		t.Fatal("legacy SSO session")
	}
	admin := find("admin")

	// source-assert: 8
	if admin.RoleARN == nil || *admin.RoleARN != "arn:aws:iam::123456789012:role/Admin" {
		t.Fatal("profile role")
	}
	keys := find("keys-only")

	// source-assert: 9
	if keys.Source != "credentials" {
		t.Fatal("credential profile source")
	}

	// source-assert: 10
	if keys.Region == nil || *keys.Region != "us-west-2" {
		t.Fatal("credential profile region")
	}
	has := func(name string) bool {
		for _, n := range names {
			if n == name {
				return true
			}
		}
		return false
	}

	// source-assert: 11
	if has("my-services") || has("corp") {
		t.Fatal("non-profile sections included")
	}
	b, e := json.Marshal(profiles)
	if e != nil {
		t.Fatal(e)
	}
	wire := string(b)

	// source-assert: 12
	if strings.Contains(wire, "AKIA") {
		t.Fatal("discovery secret leak")
	}

	// source-assert: 13
	if strings.Contains(wire, "wJalrXUtnFEMI") {
		t.Fatal("discovery secret leak")
	}

	// source-assert: 14
	if strings.Contains(wire, "FQoGZXIvYXdz") {
		t.Fatal("discovery secret leak")
	}

}

// Original source: crates/otto-aws/src/discover.rs::missing_files_yield_empty; source case SHA256 46ac0749e03069f1aac45f64033ec1e6d53e3f44cefdfec2cd9f82aa0f5ba642.
func TestOriginalAWSCase032(t *testing.T) {

	// source-assert: 1
	if len(DiscoverFrom(nil, nil)) != 0 {
		t.Fatal("absent INI inputs")
	}
	tmp := t.TempDir()

	// source-assert: 2
	if len(DiscoverFiles(filepath.Join(tmp, "nope"), filepath.Join(tmp, "nope2"))) != 0 {
		t.Fatal("absent INI files")
	}

}
