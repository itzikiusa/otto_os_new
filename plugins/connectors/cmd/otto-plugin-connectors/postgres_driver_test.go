package main

import (
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/testwire"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestPostgresWorkerUsesNativeCatalogAndPreservesErrors(t *testing.T) {
	fixture := testwire.Listen(t, func(conn net.Conn) {
		wire := pgproto3.NewBackend(conn, conn)
		message, err := wire.ReceiveStartupMessage()
		if err != nil {
			return
		}
		startup, ok := message.(*pgproto3.StartupMessage)
		if !ok || (startup.Parameters["database"] != "fixture" && startup.Parameters["database"] != "fail_fixture") {
			t.Errorf("unexpected PostgreSQL startup: %T", message)
			return
		}
		wire.Send(&pgproto3.AuthenticationCleartextPassword{})
		if wire.Flush() != nil {
			return
		}
		message, err = wire.Receive()
		password, ok := message.(*pgproto3.PasswordMessage)
		if err != nil || !ok || password.Password != "fixture-password" {
			t.Error("PostgreSQL worker did not authenticate with the resolved fixture credential")
			return
		}
		wire.Send(&pgproto3.AuthenticationOk{})
		wire.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "17.7"})
		wire.Send(&pgproto3.BackendKeyData{ProcessID: 17, SecretKey: []byte{0, 0, 0, 123}})
		wire.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if wire.Flush() != nil {
			return
		}
		for {
			message, err := wire.Receive()
			if err != nil {
				return
			}
			query, ok := message.(*pgproto3.Query)
			if !ok {
				return
			}
			switch {
			case startup.Parameters["database"] == "fixture" && query.String == "SELECT version()":
				wire.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
					{Name: []byte("version"), DataTypeOID: pgtype.TextOID, DataTypeSize: -1, TypeModifier: -1},
				}})
				wire.Send(&pgproto3.DataRow{Values: [][]byte{[]byte("PostgreSQL 17.7 fixture")}})
				wire.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			case startup.Parameters["database"] == "fixture" && strings.Contains(query.String, "SELECT nspname, version()"):
				wire.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
					{Name: []byte("nspname"), DataTypeOID: pgtype.TextOID, DataTypeSize: -1, TypeModifier: -1},
					{Name: []byte("version"), DataTypeOID: pgtype.TextOID, DataTypeSize: -1, TypeModifier: -1},
				}})
				wire.Send(&pgproto3.DataRow{Values: [][]byte{[]byte("public"), []byte("PostgreSQL 17.7 fixture")}})
				wire.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			default:
				wire.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "42703", Message: "fixture denied", Detail: "fixture detail", Position: 7})
			}
			wire.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if wire.Flush() != nil {
				return
			}
		}
	})

	requests, hostWrite := io.Pipe()
	hostRead, replies := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := servePostgresDriver(requests, replies)
		replies.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		hostRead.Close()
		hostWrite.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	send := json.NewEncoder(hostWrite)
	receive := json.NewDecoder(hostRead)
	cfg := map[string]any{"host": "127.0.0.1", "port": fixture.Port(), "database": "fixture", "user": "worker", "password": "fixture-password", "tls": map[string]any{"mode": "disabled"}, "params": map[string]any{}}
	call := func(id int, op string) postgresTestReply {
		t.Helper()
		if err := send.Encode(map[string]any{"version": 1, "id": id, "operation": op, "config": cfg}); err != nil {
			t.Fatal(err)
		}
		var result postgresTestReply
		if err := receive.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result.Version != 1 || result.ID != id {
			t.Fatalf("unexpected envelope: %+v", result)
		}
		return result
	}
	root := call(7, "schema_root")
	if root.Error != nil || !strings.Contains(string(root.Output), `"id":"db:public"`) || !strings.Contains(string(root.Output), `"server_version":"PostgreSQL 17.7 fixture"`) {
		t.Fatalf("unexpected native schema: %s, %v", root.Output, root.Error)
	}
	probe := call(8, "test")
	if probe.Error != nil || !strings.Contains(string(probe.Output), `"ok":true`) ||
		!strings.Contains(string(probe.Output), `"server_version":"PostgreSQL 17.7 fixture"`) {
		t.Fatalf("unexpected native probe: %s, %v", probe.Output, probe.Error)
	}
	cfg["database"] = "fail_fixture"
	denied := call(9, "schema_root")
	if denied.Error == nil || denied.Error.Code != "upstream" ||
		denied.Error.Detail != "fixture denied\nDETAIL: fixture detail\nSQLSTATE: 42703\nPOSITION: 7" {
		t.Fatalf("unexpected native error: %+v", denied.Error)
	}
	refused := call(10, "run")
	if refused.Error == nil || refused.Error.Code != "invalid" {
		t.Fatalf("unsupported run returned %+v", refused)
	}
	delete(cfg, "password")
	partial := call(11, "schema_root")
	if partial.Error == nil || partial.Error.Code != "invalid" {
		t.Fatalf("missing resolved credential was accepted: %+v", partial)
	}
}

type postgresTestReply struct {
	Version int             `json:"version"`
	ID      int             `json:"id"`
	Output  json.RawMessage `json:"output"`
	Error   *struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	} `json:"error"`
}
