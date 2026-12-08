package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/testwire"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestPostgresWorkerCancelsExactTrackedNativeQuery(t *testing.T) {
	parser := os.Getenv("OTTO_SQLAST_WORKER")
	if parser == "" {
		t.Skip("OTTO_SQLAST_WORKER points to the verified parser fixture")
	}
	running := make(chan struct{})
	stopped := make(chan struct{})
	var start, stop sync.Once
	var connectionIDs, cancelCalls atomic.Uint32
	const firstPID = 5001

	fixture := testwire.Listen(t, func(conn net.Conn) {
		pid := 5000 + connectionIDs.Add(1)
		wire := pgproto3.NewBackend(conn, conn)
		if _, err := wire.ReceiveStartupMessage(); err != nil {
			return
		}
		wire.Send(&pgproto3.AuthenticationOk{})
		wire.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "17.7"})
		wire.Send(&pgproto3.BackendKeyData{ProcessID: pid, SecretKey: []byte{0, 0, 0, 42}})
		wire.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if wire.Flush() != nil {
			return
		}
		var statement string
		var params [][]byte
		for {
			message, err := wire.Receive()
			if err != nil {
				return
			}
			switch m := message.(type) {
			case *pgproto3.Query:
				if strings.Contains(m.String, "pg_backend_pid()") {
					wire.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
						{Name: []byte("pg_backend_pid"), DataTypeOID: pgtype.Int4OID, DataTypeSize: 4},
					}})
					wire.Send(&pgproto3.DataRow{Values: [][]byte{strconv.AppendUint(nil, uint64(pid), 10)}})
					wire.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
				} else {
					wire.Send(&pgproto3.CommandComplete{CommandTag: []byte("SET")})
				}
				wire.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			case *pgproto3.Parse:
				statement = m.Query
				wire.Send(&pgproto3.ParseComplete{})
			case *pgproto3.Bind:
				params = m.Parameters
				wire.Send(&pgproto3.BindComplete{})
			case *pgproto3.Describe:
				if !strings.Contains(statement, "pg_cancel_backend") {
					wire.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
						{Name: []byte("answer"), DataTypeOID: pgtype.Int4OID, DataTypeSize: 4, Format: pgtype.BinaryFormatCode},
					}})
				}
			case *pgproto3.Execute:
				if strings.Contains(statement, "pg_cancel_backend") {
					if pid == firstPID || len(params) != 1 ||
						(string(params[0]) != "5001" && (len(params[0]) != 4 || binary.BigEndian.Uint32(params[0]) != firstPID)) {
						t.Errorf("PostgreSQL cancellation used wrong connection %d or PID %v", pid, params)
					}
					cancelCalls.Add(1)
					stop.Do(func() { close(stopped) })
					wire.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
				} else if strings.Contains(statement, "SELECT 42") {
					start.Do(func() { close(running) })
					select {
					case <-stopped:
						wire.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "57014", Message: "canceling statement due to user request"})
					case <-time.After(5 * time.Second):
						t.Error("native PostgreSQL query never received cancellation")
						return
					}
				} else {
					wire.Send(&pgproto3.DataRow{Values: [][]byte{{0, 0, 0, 19}}})
					wire.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
				}
			case *pgproto3.Sync:
				wire.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			default:
				return
			}
			if wire.Flush() != nil {
				return
			}
		}
	})

	input, writer := io.Pipe()
	reader, output := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := servePostgresDriverWithParser(parser, input, output)
		output.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		writer.Close()
		reader.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	send := json.NewEncoder(writer)
	receive := json.NewDecoder(reader)
	config := map[string]any{
		"host": "127.0.0.1", "port": fixture.Port(), "user": "fixture", "database": "fixture",
		"password": "fixture-password", "tls": map[string]any{"mode": "disabled"}, "params": map[string]any{},
	}
	if err := send.Encode(map[string]any{"version": 1, "id": 1, "track_id": 41, "operation": "run", "config": config, "query": map[string]any{"statement": "SELECT 42 AS answer"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-running:
	case <-time.After(5 * time.Second):
		t.Fatal("tracked PostgreSQL run did not reach native wire")
	}
	if err := send.Encode(map[string]any{"version": 1, "id": 2, "operation": "query_cancel", "track_id": 41}); err != nil {
		t.Fatal(err)
	}
	replies := map[int]postgresTestReply{}
	for range 2 {
		var reply postgresTestReply
		if err := receive.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		replies[reply.ID] = reply
	}
	if reply := replies[2]; reply.Error != nil || string(reply.Output) != "true" || cancelCalls.Load() != 1 {
		t.Fatalf("native cancel reply %+v, calls %d", reply, cancelCalls.Load())
	}
	if queryErr := replies[1].Error; queryErr == nil || queryErr.Code != "upstream" || !strings.Contains(queryErr.Detail, "SQLSTATE: 57014") {
		t.Fatalf("unmatched PostgreSQL cancel result %+v", replies[1])
	}
	if err := send.Encode(map[string]any{"version": 1, "id": 3, "track_id": 42, "operation": "run", "config": config, "query": map[string]any{"statement": "SELECT 19 AS answer"}}); err != nil {
		t.Fatal(err)
	}
	var next postgresTestReply
	if err := receive.Decode(&next); err != nil {
		t.Fatal(err)
	}
	if next.ID != 3 || next.Error != nil || !strings.Contains(string(next.Output), `"rows":[[19]]`) {
		t.Fatalf("next query was affected by earlier cancellation: %+v", next)
	}
	if err := send.Encode(map[string]any{"version": 1, "id": 4, "operation": "query_cancel", "track_id": 41}); err != nil {
		t.Fatal(err)
	}
	var stale postgresTestReply
	if err := receive.Decode(&stale); err != nil {
		t.Fatal(err)
	}
	if stale.ID != 4 || stale.Error != nil || string(stale.Output) != "false" || cancelCalls.Load() != 1 {
		t.Fatalf("retired query cancellation reached a new checkout: %+v, calls %d", stale, cancelCalls.Load())
	}
}
