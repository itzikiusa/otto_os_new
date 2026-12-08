package discover

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverUsesStandardOverridesAndReturnsMetadataOnly(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	credentials := filepath.Join(dir, "credentials")
	t.Setenv("AWS_CONFIG_FILE", config)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentials)
	write(t, config, `
[default]
region = us-east-1
[profile stage]
SSO_SESSION = corp
role_arn = arn:aws:iam::000000000000:role/Stage
s3 =
  region = ignored-as-nested
[profile former]
sso_start_url = https://former.example.test/start
[sso-session corp]
sso_start_url = https://corp.example.test/start
[services ignored]
s3 =
  endpoint_url = https://synthetic.example.test/
`)
	write(t, credentials, `
[default]
region = us-west-2
aws_access_key_id = fixture-access-key
[stage]
region = eu-central-1
aws_secret_access_key = fixture-secret-key
[z-keys-only]
aws_session_token = fixture-session-token
[a-keys-only]
region = ap-south-1
`)
	output, err := Handle(nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"profiles":[{"name":"default","region":"us-east-1","source":"config"},{"name":"former","sso_start_url":"https://former.example.test/start","source":"config"},{"name":"stage","region":"eu-central-1","sso_start_url":"https://corp.example.test/start","sso_session":"corp","role_arn":"arn:aws:iam::000000000000:role/Stage","source":"config"},{"name":"a-keys-only","region":"ap-south-1","source":"credentials"},{"name":"z-keys-only","source":"credentials"}]}`
	if string(data) != want || strings.Contains(string(data), "fixture-") {
		t.Fatalf("got %s\nwant %s", data, want)
	}
}

func TestDiscoverIgnoresMissingAndInvalidUTF8Files(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	t.Setenv("AWS_CONFIG_FILE", config)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "missing"))
	write(t, config, "[default]\nregion=invalid\xff\n")
	output, err := Handle(nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(output)
	if err != nil || string(data) != `{"profiles":[]}` {
		t.Fatalf("got %s, %v", data, err)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
