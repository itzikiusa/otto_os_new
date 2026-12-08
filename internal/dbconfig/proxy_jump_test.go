package dbconfig

import (
	"encoding/json"
	"testing"

	"otto/internal/connectionsrepo"
)

func TestParsePreservesSSHTunnelProxyJumpFromSavedProfile(t *testing.T) {
	conn := connectionsrepo.Connection{
		ID:     "conn-proxyjump-1",
		Name:   "Prod PG via Jump",
		Kind:   "postgres",
		Params: json.RawMessage(`{"host":"db.internal","port":5432,"user":"reader","db":"app","ssh":{"host":"bastion.internal","port":22,"user":"ops","proxy_jump":"edge@jump.internal:2200"}}`),
	}
	parsed, err := Parse(conn, nil)
	if err != nil {
		t.Fatalf("dbconfig.Parse: %v", err)
	}
	if parsed.SSH == nil || parsed.SSH.ProxyJump == nil || *parsed.SSH.ProxyJump != "edge@jump.internal:2200" {
		t.Fatalf("expected dbconfig.Parse to preserve ssh.proxy_jump, got %+v", parsed.SSH)
	}
}
