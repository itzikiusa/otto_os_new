package connectioncmd

import (
	"encoding/json"
	"reflect"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
)

func TestNewConnectionSaveDefaultsForPostgresAndMongoDB(t *testing.T) {
	// 1. Minimal New Connection save for PostgreSQL (only host filled, optional port/user/db blank) builds valid psql with warn_argv=false.
	pgSpec, pgWarn, err := BuildCommand(connectionsrepo.Connection{
		Kind:   connectionsrepo.Postgres,
		Params: json.RawMessage(`{"host":"pg.internal"}`),
	}, ptr("pg-secret"), sshplan.TerminalOptions{})
	if err != nil {
		t.Fatalf("postgres default save: %v", err)
	}
	if pgSpec.Program != "psql" || !reflect.DeepEqual(pgSpec.Args, []string{"-h", "pg.internal"}) ||
		!reflect.DeepEqual(pgSpec.Env, [][2]string{{"PGPASSWORD", "pg-secret"}}) || pgWarn {
		t.Fatalf("unexpected postgres default command: spec=%+v warn=%v", pgSpec, pgWarn)
	}

	// 2. Minimal New Connection save for MongoDB without credentials does not warn; with {secret} or inline password MUST set warn_argv=true matching ConnectionForm argv-warning banner & Rust builders.rs.
	_, plainWarn, err := BuildCommand(connectionsrepo.Connection{
		Kind:   connectionsrepo.Mongodb,
		Params: json.RawMessage(`{"conn_string":"mongodb://127.0.0.1:27017/app"}`),
	}, nil, sshplan.TerminalOptions{})
	if err != nil || plainWarn {
		t.Fatalf("plain mongodb should not warn: warn=%v err=%v", plainWarn, err)
	}
	_, secretWarn, err := BuildCommand(connectionsrepo.Connection{
		Kind:   connectionsrepo.Mongodb,
		Params: json.RawMessage(`{"conn_string":"mongodb://app:{secret}@127.0.0.1:27017/app"}`),
	}, ptr("mongo-pw"), sshplan.TerminalOptions{})
	if err != nil || !secretWarn {
		t.Fatalf("mongodb {secret} must set warn_argv=true: warn=%v err=%v", secretWarn, err)
	}
	_, inlineWarn, err := BuildCommand(connectionsrepo.Connection{
		Kind:   connectionsrepo.Mongodb,
		Params: json.RawMessage(`{"conn_string":"mongodb://app:inlinepw@127.0.0.1:27017/app"}`),
	}, nil, sshplan.TerminalOptions{})
	if err != nil || !inlineWarn {
		t.Fatalf("mongodb inline password must set warn_argv=true: warn=%v err=%v", inlineWarn, err)
	}
}
