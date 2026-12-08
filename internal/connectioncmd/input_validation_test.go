package connectioncmd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/sshplan"
)

func assertInvalidError(t *testing.T, err error, wantSubstr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected invalid error containing %q, got nil", wantSubstr)
	}
	var domainErr core.Error
	if !errors.As(err, &domainErr) || domainErr.Kind != core.Invalid {
		t.Fatalf("expected core.Invalid error, got %T (%v)", err, err)
	}
	if status, _ := core.AsProblem(err); status != 400 {
		t.Fatalf("expected HTTP 400 problem mapping, got %d (%v)", status, err)
	}
	if wantSubstr != "" && !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("error %q does not contain %q", err.Error(), wantSubstr)
	}
}

func TestRejectExplicitZeroPortAndPreserveDefaultPorts(t *testing.T) {
	kinds := []connectionsrepo.ConnectionKind{
		connectionsrepo.Mysql,
		connectionsrepo.Postgres,
		connectionsrepo.Redis,
		connectionsrepo.Clickhouse,
		connectionsrepo.SSH,
		connectionsrepo.Mongodb,
	}
	invalidZeroPorts := []string{
		`{"host":"127.0.0.1","port":0,"user":"u"}`,
		`{"host":"127.0.0.1","port":"0","user":"u"}`,
		`{"host":"127.0.0.1","port":"+0","user":"u"}`,
		`{"host":"127.0.0.1","port":"000","user":"u"}`,
	}
	for _, kind := range kinds {
		want := kind.String() + ": param 'port' must be a port number"
		for _, raw := range invalidZeroPorts {
			params := json.RawMessage(raw)
			assertInvalidError(t, Validate(kind, params, false), want)
			_, _, err := BuildCommand(connectionsrepo.Connection{Kind: kind, Params: params}, nil, sshplan.TerminalOptions{})
			assertInvalidError(t, err, want)
		}
		for _, raw := range []string{
			`{"host":"127.0.0.1","user":"u"}`,
			`{"host":"127.0.0.1","port":null,"user":"u"}`,
			`{"host":"127.0.0.1","port":"","user":"u"}`,
			`{"host":"127.0.0.1","port":1,"user":"u"}`,
			`{"host":"127.0.0.1","port":65535,"user":"u"}`,
			`{"host":"127.0.0.1","port":"3306","user":"u"}`,
			`{"host":"127.0.0.1","port":"+5432","user":"u"}`,
		} {
			if err := Validate(kind, json.RawMessage(raw), false); err != nil {
				t.Fatalf("kind=%s valid params %s unexpectedly rejected: %v", kind, raw, err)
			}
		}
	}
}

func TestRejectControlCharsInDBHostUserAndMongoURI(t *testing.T) {
	hostKinds := []connectionsrepo.ConnectionKind{
		connectionsrepo.Mysql,
		connectionsrepo.Postgres,
		connectionsrepo.Redis,
		connectionsrepo.Clickhouse,
		connectionsrepo.Mongodb,
	}
	badHosts := []string{
		`127.0.0.1\r\nevil`,
		`127.0.0.1\nevil`,
		`127.0.0.1\u0000evil`,
		`127.0.0.1\u001bevil`,
	}
	badUsers := []string{
		`u\r\nevil`,
		`u\nevil`,
		`u\u0000evil`,
		`u\u0085evil`,
	}
	for _, kind := range hostKinds {
		for _, host := range badHosts {
			raw := json.RawMessage(`{"host":"` + host + `","port":3306,"user":"u"}`)
			want := kind.String() + ": param 'host' must not contain control characters"
			assertInvalidError(t, Validate(kind, raw, false), want)
			_, _, err := BuildCommand(connectionsrepo.Connection{Kind: kind, Params: raw}, nil, sshplan.TerminalOptions{})
			assertInvalidError(t, err, want)
		}
		for _, user := range badUsers {
			raw := json.RawMessage(`{"host":"127.0.0.1","port":3306,"user":"` + user + `"}`)
			want := kind.String() + ": param 'user' must not contain control characters"
			assertInvalidError(t, Validate(kind, raw, false), want)
			_, _, err := BuildCommand(connectionsrepo.Connection{Kind: kind, Params: raw}, nil, sshplan.TerminalOptions{})
			assertInvalidError(t, err, want)
		}
	}
	for _, uri := range []string{
		`mongodb://u:p@127.0.0.1\r\nevil:27017/db`,
		`mongodb://u\u0000evil@127.0.0.1:27017/db`,
	} {
		raw := json.RawMessage(`{"conn_string":"` + uri + `"}`)
		want := "mongodb: param 'conn_string' must not contain control characters"
		assertInvalidError(t, Validate(connectionsrepo.Mongodb, raw, false), want)
	}
	// Valid DB hosts/users — including spaces in DB user (matching Rust builders.rs:1051)
	// and IPv6/Unicode/punctuation — must remain accepted.
	for _, tc := range []struct {
		kind   connectionsrepo.ConnectionKind
		params string
	}{
		{connectionsrepo.Clickhouse, `{"host":"ch.internal","user":"a b","db":"x;touch /tmp/fixture","jump":"bastion"}`},
		{connectionsrepo.Postgres, `{"host":"::1","port":5432,"user":"u'\\@#"}`},
		{connectionsrepo.Mysql, `{"host":"db.example.test","port":3306,"user":"alice_ü"}`},
		{connectionsrepo.Redis, `{"host":"[fe80::1]","port":6379,"user":"acl-user"}`},
		{connectionsrepo.Mongodb, `{"conn_string":"mongodb://app:{secret}@127.0.0.1:27017/app"}`},
	} {
		if err := Validate(tc.kind, json.RawMessage(tc.params), false); err != nil {
			t.Fatalf("kind=%s valid params %s rejected: %v", tc.kind, tc.params, err)
		}
	}
}
