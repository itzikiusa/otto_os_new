package postgres

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
)

type wireColumn struct {
	name string
	oid  uint32
}
type wireRequest struct {
	SQL      string
	Params   [][]byte
	Formats  []int16
	PID      uint32
	ReadOnly bool
	exchange int
}
type wireResult struct {
	columns     []wireColumn
	rows        [][]any
	tag         string
	failure     *pgproto3.ErrorResponse
	before      func()
	lateFailure *pgproto3.ErrorResponse
}
type wireFixture struct {
	t                 *testing.T
	listener          net.Listener
	mu                sync.Mutex
	connections       map[net.Conn]bool
	queries           []wireRequest
	cancels           []uint32
	wg                sync.WaitGroup
	next              atomic.Uint32
	handler           func(wireRequest) wireResult
	describeStatement func(string) []pgproto3.FieldDescription
	tls               *tls.Config
	setupDelay        time.Duration
	failSetupSQL      string
	resetGate         <-chan struct{}
	resetStarted      chan<- struct{}
}

type rawWireCell []byte

func newWireFixture(t *testing.T, handler func(wireRequest) wireResult) *wireFixture {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &wireFixture{t: t, listener: listener, connections: map[net.Conn]bool{}, handler: handler}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		for {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			f.mu.Lock()
			f.connections[conn] = true
			f.mu.Unlock()
			f.wg.Add(1)
			go func() {
				defer f.wg.Done()
				defer conn.Close()
				defer func() { f.mu.Lock(); delete(f.connections, conn); f.mu.Unlock() }()
				f.serve(conn)
			}()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		f.mu.Lock()
		for conn := range f.connections {
			conn.Close()
		}
		f.mu.Unlock()
		f.wg.Wait()
	})
	return f
}

func (f *wireFixture) config() model.Config {
	cfg := fixtureConfig()
	cfg.Port = uint16(f.listener.Addr().(*net.TCPAddr).Port)
	return model.FromConfig(cfg)
}

func (f *wireFixture) seen() []wireRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wireRequest(nil), f.queries...)
}

func (f *wireFixture) response(req wireRequest) wireResult {
	f.mu.Lock()
	f.queries = append(f.queries, req)
	failedSetup := req.SQL == f.failSetupSQL && f.failSetupSQL != ""
	f.mu.Unlock()
	if failedSetup {
		return wireResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "42501", Message: "private fixture setup denied"}}
	}
	sql := strings.ToUpper(strings.TrimSpace(req.SQL))
	if strings.Contains(sql, "SELECT PG_BACKEND_PID()") {
		f.mu.Lock()
		delay := f.setupDelay
		f.mu.Unlock()
		time.Sleep(delay)
		return wireResult{columns: []wireColumn{{"pg_backend_pid", pgtype.Int4OID}}, rows: [][]any{{int32(req.PID)}}, tag: "SELECT 1"}
	}
	if strings.HasPrefix(sql, "SET ") || strings.HasPrefix(sql, "RESET ") || strings.HasPrefix(sql, "BEGIN") || sql == "ROLLBACK" || sql == "COMMIT" {
		if sql == "RESET STATEMENT_TIMEOUT" {
			f.mu.Lock()
			gate, started := f.resetGate, f.resetStarted
			f.mu.Unlock()
			if started != nil {
				started <- struct{}{}
			}
			if gate != nil {
				<-gate
			}
		}
		return wireResult{tag: "SET"}
	}
	if f.handler != nil {
		return f.handler(req)
	}
	return wireResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "XX000", Message: "unhandled private fixture query"}}
}

func (f *wireFixture) serve(raw net.Conn) {
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn := raw
	backend := pgproto3.NewBackend(conn, conn)
	startup, err := backend.ReceiveStartupMessage()
	if err != nil {
		return
	}
	if _, ok := startup.(*pgproto3.SSLRequest); ok {
		f.mu.Lock()
		tlsConfig := f.tls
		f.mu.Unlock()
		if tlsConfig == nil {
			_, _ = conn.Write([]byte{'N'})
		} else {
			_, _ = conn.Write([]byte{'S'})
			secured := tls.Server(conn, tlsConfig)
			if secured.Handshake() != nil {
				return
			}
			conn = secured
			backend = pgproto3.NewBackend(conn, conn)
		}
		startup, err = backend.ReceiveStartupMessage()
		if err != nil {
			return
		}
	}
	if cancel, ok := startup.(*pgproto3.CancelRequest); ok {
		f.mu.Lock()
		f.cancels = append(f.cancels, cancel.ProcessID)
		f.mu.Unlock()
		return
	}
	initial, ok := startup.(*pgproto3.StartupMessage)
	if !ok {
		return
	}
	if initial.Parameters["user"] != "fixture-user" {
		backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "28000", Message: "private fixture user mismatch"})
		_ = backend.Flush()
		return
	}
	backend.Send(&pgproto3.AuthenticationCleartextPassword{})
	if backend.Flush() != nil {
		return
	}
	auth, err := backend.Receive()
	if err != nil {
		return
	}
	password, ok := auth.(*pgproto3.PasswordMessage)
	if !ok || password.Password != "fixture-password" {
		backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "28P01", Message: "private fixture authentication rejected"})
		_ = backend.Flush()
		return
	}
	pid := f.next.Add(1) + 1000
	backend.Send(&pgproto3.AuthenticationOk{})
	for _, p := range [][2]string{{"server_version", "16.0-private-fixture"}, {"client_encoding", "UTF8"}, {"server_encoding", "UTF8"}, {"DateStyle", "ISO, MDY"}, {"TimeZone", "UTC"}, {"integer_datetimes", "on"}} {
		backend.Send(&pgproto3.ParameterStatus{Name: p[0], Value: p[1]})
	}
	backend.Send(&pgproto3.BackendKeyData{ProcessID: pid, SecretKey: []byte{0, 0, 0, 123}})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if backend.Flush() != nil {
		return
	}
	prepared := map[string]string{}
	var pending wireRequest
	var formats []int16
	var describe bool
	status := byte('I')
	readOnly := false
	failed := false
	exchange := 0
	updateTransaction := func(sql string) {
		upper := strings.ToUpper(sql)
		if strings.HasPrefix(upper, "BEGIN") {
			status = 'T'
			readOnly = strings.HasPrefix(upper, "BEGIN READ ONLY")
		}
		if upper == "ROLLBACK" || upper == "COMMIT" {
			status = 'I'
			readOnly = false
		}
	}
	for {
		message, err := backend.Receive()
		if err != nil {
			return
		}
		switch message := message.(type) {
		case *pgproto3.Terminate:
			return
		case *pgproto3.Query:
			req := wireRequest{SQL: message.String, PID: pid, ReadOnly: readOnly, exchange: exchange}
			out := f.response(req)
			updateTransaction(req.SQL)
			if !f.send(backend, out, nil, true) {
				return
			}
			if out.failure != nil && status == 'T' {
				status = 'E'
			}
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: status})
			exchange++
			if backend.Flush() != nil {
				return
			}
		case *pgproto3.Parse:
			if failed {
				continue
			}
			prepared[message.Name] = message.Query
			backend.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Bind:
			if failed {
				continue
			}
			pending = wireRequest{SQL: prepared[message.PreparedStatement], PID: pid, ReadOnly: readOnly, Formats: append([]int16(nil), message.ParameterFormatCodes...)}
			for _, raw := range message.Parameters {
				pending.Params = append(pending.Params, append([]byte(nil), raw...))
			}
			formats = append([]int16(nil), message.ResultFormatCodes...)
			backend.Send(&pgproto3.BindComplete{})
		case *pgproto3.Describe:
			if failed {
				continue
			}
			f.mu.Lock()
			describeStatement := f.describeStatement
			f.mu.Unlock()
			if message.ObjectType == 'S' && describeStatement != nil {
				backend.Send(&pgproto3.ParameterDescription{})
				fields := describeStatement(prepared[message.Name])
				if len(fields) == 0 {
					backend.Send(&pgproto3.NoData{})
				} else {
					backend.Send(&pgproto3.RowDescription{Fields: fields})
				}
			} else {
				describe = true
			}
		case *pgproto3.Execute:
			if failed {
				continue
			}
			pending.exchange = exchange
			out := f.response(pending)
			if !f.send(backend, out, formats, describe) {
				return
			}
			describe = false
			if out.failure != nil {
				failed = true
				if status == 'T' {
					status = 'E'
				}
			} else {
				updateTransaction(pending.SQL)
			}
		case *pgproto3.Sync:
			failed = false
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: status})
			exchange++
			if backend.Flush() != nil {
				return
			}
		case *pgproto3.Flush:
			if backend.Flush() != nil {
				return
			}
		case *pgproto3.Close:
			backend.Send(&pgproto3.CloseComplete{})
		default:
			f.t.Errorf("unsupported private fixture message %T", message)
			return
		}
	}
}

func (f *wireFixture) send(backend *pgproto3.Backend, out wireResult, formats []int16, describe bool) bool {
	if out.before != nil {
		out.before()
	}
	if out.failure != nil {
		backend.Send(out.failure)
		return true
	}
	if describe {
		if len(out.columns) == 0 {
			backend.Send(&pgproto3.NoData{})
		} else {
			fields := make([]pgproto3.FieldDescription, len(out.columns))
			for i, col := range out.columns {
				format := int16(0)
				if len(formats) == 1 {
					format = formats[0]
				} else if i < len(formats) {
					format = formats[i]
				}
				fields[i] = pgproto3.FieldDescription{Name: []byte(col.name), DataTypeOID: col.oid, DataTypeSize: -1, TypeModifier: -1, Format: format}
			}
			backend.Send(&pgproto3.RowDescription{Fields: fields})
		}
	}
	types := pgtype.NewMap()
	for _, row := range out.rows {
		values := make([][]byte, len(row))
		for i, value := range row {
			if raw, ok := value.(rawWireCell); ok {
				values[i] = []byte(raw)
				continue
			}
			format := int16(0)
			if len(formats) == 1 {
				format = formats[0]
			} else if i < len(formats) {
				format = formats[i]
			}
			data, err := types.Encode(out.columns[i].oid, format, value, nil)
			if err != nil {
				f.t.Errorf("private fixture encoding: %v", err)
				return false
			}
			values[i] = data
		}
		backend.Send(&pgproto3.DataRow{Values: values})
		if backend.Flush() != nil {
			return false
		}
	}
	tag := out.tag
	if tag == "" {
		tag = "SELECT " + strconv.Itoa(len(out.rows))
	}
	backend.Send(&pgproto3.CommandComplete{CommandTag: []byte(tag)})
	if out.lateFailure != nil {
		backend.Send(out.lateFailure)
	}
	return true
}

func fixtureContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}
func fixtureRows(names []string, oids []uint32, rows ...[]any) wireResult {
	out := wireResult{rows: rows}
	for i, name := range names {
		out.columns = append(out.columns, wireColumn{name, oids[i]})
	}
	return out
}
func unsupportedFixture(req wireRequest) wireResult {
	return wireResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "XX000", Message: fmt.Sprintf("unexpected fixture SQL: %s", req.SQL)}}
}
