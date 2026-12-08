package channels

import (
	"strings"
	"testing"
)

func TestReceiveSecretsSourceCases(t *testing.T) {
	for _, s := range []string{"cargo test -p otto-channels --lib", "git log -p --stat", "ssh -p 2222 host", "Basic authentication is disabled; the token expired.", "ls -la ~/code && echo done"} {
		if got := redactSecrets(s, false); got != s {
			t.Fatalf("prose %q", got)
		}
	}
	for _, x := range [][2]string{
		{"export JIRA_TOKEN=abc123 && PGPASSWORD='s3cret' psql", "export JIRA_TOKEN=[redacted] && PGPASSWORD='[redacted]' psql"},
		{"tool --password hunter2 --token=xyz789 --verbose", "tool --password [redacted] --token=[redacted] --verbose"},
		{"mysql -uroot -pS3cret db", "mysql -uroot -p[redacted] db"},
		{"curl -u admin:hunter2 https://h", "curl -u admin:[redacted] https://h"},
		{"curl -u abc:abc x", "curl -u abc:[redacted] x"}, {"mysql -pp", "mysql -p[redacted]"},
		{"git clone https://bob:mock-template-password@github.com/o/r.git", "git clone https://bob:[redacted]@github.com/o/r.git"},
		{"git clone ssh://git@github.com/o/r.git", "git clone ssh://git@github.com/o/r.git"},
	} {
		if got := redactSecrets(x[0], false); got != x[1] {
			t.Fatalf("%q got %q want %q", x[0], got, x[1])
		}
	}
	for _, s := range []string{`curl -H "Authorization: Bearer abc123def456ghi" https://api.x.io`, "curl -H 'Authorization: Basic dXNlcjpwYXNzMTIz' x", "curl -H 'PRIVATE-TOKEN: glpat-1234abcd5678' x"} {
		got := redactSecrets(s, false)
		for _, secret := range []string{"abc123def456ghi", "dXNlcjpwYXNzMTIz", "glpat-1234abcd5678"} {
			if strings.Contains(got, secret) {
				t.Fatal(got)
			}
		}
	}
	if got := redactSecrets(`curl -H "Authorization: Bearer abc123def456ghi" https://api.x.io`, false); !strings.Contains(got, `Authorization: Bearer [redacted]"`) {
		t.Fatal(got)
	}
	got := redactSecrets("echo eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig AKIAIOSFODNN7EXAMPLE", false)
	if strings.Contains(got, "eyJhbGci") || strings.Contains(got, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatal(got)
	}
	got = redactSecrets("cat <<EOF\n-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNz\n-----END OPENSSH PRIVATE KEY-----\nEOF", false)
	if strings.Contains(got, "b3BlbnNz") || !strings.HasSuffix(got, "\nEOF") {
		t.Fatal(got)
	}
	s := "ask jane.doe@example.com about it"
	if redactSecrets(s, true) != s || strings.Contains(redactSecrets(s, false), "jane.doe@example.com") {
		t.Fatal("email policy")
	}
}
