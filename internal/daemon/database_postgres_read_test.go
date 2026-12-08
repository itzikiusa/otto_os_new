package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func recordedPostgresSQLWorker(t *testing.T) sqlast.WorkerStarter {
	t.Helper()
	type recordedCase struct {
		Dialect sqlast.Dialect      `json:"dialect"`
		SQL     string              `json:"sql"`
		Result  json.RawMessage     `json:"result"`
		Error   *sqlast.WorkerError `json:"error"`
	}
	loadCases := func(rel ...string) []recordedCase {
		raw, err := os.ReadFile(filepath.Join(rel...))
		if err != nil {
			t.Fatalf("read pinned postgres sqlast fixture %v: %v", rel, err)
		}
		var doc struct {
			Cases []recordedCase `json:"cases"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("decode pinned postgres sqlast fixture %v: %v", rel, err)
		}
		return doc.Cases
	}

	type parseKey struct {
		dialect sqlast.Dialect
		sql     string
	}
	parseTable := map[parseKey]json.RawMessage{}
	for _, c := range loadCases("..", "dbdrivers", "sqlaccess", "testdata", "parser-documents.json") {
		if c.Dialect == sqlast.Postgres && c.Error == nil {
			parseTable[parseKey{dialect: c.Dialect, sql: c.SQL}] = c.Result
		}
	}

	var selectOneTokens json.RawMessage
	for _, c := range loadCases("..", "dbdrivers", "mysql", "testdata", "mysql-local-infile.json") {
		if c.Dialect == sqlast.Mysql && c.SQL == "SELECT 1" && c.Error == nil {
			selectOneTokens = c.Result
			break
		}
	}
	if len(selectOneTokens) == 0 {
		t.Fatal("missing pinned SELECT 1 token fixture")
	}

	return func(context.Context, string) (sqlast.Worker, error) {
		peerIn, input := io.Pipe()
		output, peerOut := io.Pipe()
		w := &recordedSQLASTWorker{input: input, output: output, peerIn: peerIn, peerOut: peerOut, done: make(chan struct{})}
		go func() {
			defer w.Kill()
			for {
				frame, err := sqlast.ReadFrame(peerIn, sqlast.MaxChunkBytes)
				if err != nil {
					return
				}
				var req sqlast.Request
				if json.Unmarshal(frame, &req) != nil {
					return
				}
				var body []byte
				if req.Op == "parse" || req.Op == "tokenize" || req.Op == "format" {
					body, err = io.ReadAll(sqlast.NewChunkReader(peerIn, sqlast.MaxChunkBytes))
					if err != nil {
						return
					}
				}
				status := "result"
				var payload []byte
				switch req.Op {
				case "hello":
					payload = []byte(`{"parser_version":"` + sqlast.ParserVersion + `"}`)
				case "parse":
					if res, ok := parseTable[parseKey{dialect: req.Dialect, sql: string(body)}]; ok {
						payload = res
					} else {
						status = "error"
						payload, _ = json.Marshal(sqlast.WorkerError{Kind: "syntax", Message: "unrecorded postgres parse fixture SQL: " + string(body)})
					}
				case "tokenize":
					if req.Dialect == sqlast.Generic && string(body) == "SELECT 1" {
						payload = selectOneTokens
					} else {
						status = "error"
						payload, _ = json.Marshal(sqlast.WorkerError{Kind: "tokenize", Message: "unrecorded postgres tokenize fixture SQL: " + string(body)})
					}
				default:
					status = "error"
					payload, _ = json.Marshal(sqlast.WorkerError{Kind: "protocol", Message: "unsupported op in postgres fixture: " + req.Op})
				}
				hdr, _ := json.Marshal(map[string]any{"protocol": sqlast.ProtocolVersion, "id": req.ID, "status": status})
				if sqlast.WriteFrame(peerOut, hdr, sqlast.MaxChunkBytes) != nil {
					return
				}
				if sqlast.WriteChunks(peerOut, bytes.NewReader(payload), sqlast.MaxChunkBytes) != nil {
					return
				}
			}
		}()
		return w, nil
	}
}

type pgFixtureCol struct {
	name string
	oid  uint32
}

type pgFixtureResult struct {
	cols    []pgFixtureCol
	rows    [][]any
	tag     string
	failure *pgproto3.ErrorResponse
}

type syntheticPostgresPeer struct {
	server           *testwire.Server
	expectedUser     string
	expectedSecret   string
	expectedDB       string
	nextPID          atomic.Uint32
	connections      atomic.Int32
	authVerified     atomic.Int32
	readOnlyBegins   atomic.Int32
	timeoutHits      atomic.Int32
	cancelHits       atomic.Int32
	writeHits        atomic.Int32
	queryHits        atomic.Int32
	holdNextRead     atomic.Bool
	heldPID          atomic.Int32
	heldStarted      chan struct{}
	heldCanceled     chan struct{}
	heldOnce         sync.Once
	cancelSignalOnce sync.Once
}

func startSyntheticPostgresPeer(t *testing.T, user, secret, db string) *syntheticPostgresPeer {
	t.Helper()
	p := &syntheticPostgresPeer{
		expectedUser:   user,
		expectedSecret: secret,
		expectedDB:     db,
		heldStarted:    make(chan struct{}),
		heldCanceled:   make(chan struct{}),
	}
	p.server = testwire.Listen(t, func(c net.Conn) {
		p.connections.Add(1)
		p.serve(c)
	})
	return p
}

func (p *syntheticPostgresPeer) send(backend *pgproto3.Backend, out pgFixtureResult, formats []int16, describe bool) bool {
	if out.failure != nil {
		backend.Send(out.failure)
		return true
	}
	if describe {
		if len(out.cols) == 0 {
			backend.Send(&pgproto3.NoData{})
		} else {
			fields := make([]pgproto3.FieldDescription, len(out.cols))
			for i, col := range out.cols {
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
			format := int16(0)
			if len(formats) == 1 {
				format = formats[0]
			} else if i < len(formats) {
				format = formats[i]
			}
			data, err := types.Encode(out.cols[i].oid, format, value, nil)
			if err != nil {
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
	return true
}

func (p *syntheticPostgresPeer) handleSQL(sql string, pid uint32, params [][]byte, paramFormat int16, lastTimeoutMS *int) pgFixtureResult {
	trimmed := strings.TrimSpace(sql)
	upper := strings.ToUpper(trimmed)
	switch {
	case strings.HasPrefix(upper, "BEGIN READ ONLY"):
		p.readOnlyBegins.Add(1)
		*lastTimeoutMS = 0
		if strings.Contains(trimmed, "SET LOCAL statement_timeout = 50") {
			*lastTimeoutMS = 50
			p.timeoutHits.Add(1)
		}
		return pgFixtureResult{tag: "BEGIN"}
	case strings.HasPrefix(upper, "SET ") || strings.HasPrefix(upper, "RESET ") || upper == "ROLLBACK" || upper == "COMMIT":
		return pgFixtureResult{tag: "SET"}
	case strings.Contains(upper, "SELECT PG_BACKEND_PID()"):
		return pgFixtureResult{cols: []pgFixtureCol{{"pg_backend_pid", pgtype.Int4OID}}, rows: [][]any{{int32(pid)}}, tag: "SELECT 1"}
	case strings.Contains(upper, "PG_CANCEL_BACKEND"):
		if len(params) > 0 {
			var gotPID int32
			err := pgtype.NewMap().Scan(pgtype.Int4OID, paramFormat, params[0], &gotPID)
			if err == nil && gotPID > 0 && gotPID == p.heldPID.Load() {
				p.cancelHits.Add(1)
				p.cancelSignalOnce.Do(func() { close(p.heldCanceled) })
			}
		}
		return pgFixtureResult{cols: []pgFixtureCol{{"pg_cancel_backend", pgtype.BoolOID}}, rows: [][]any{{true}}, tag: "SELECT 1"}
	case strings.Contains(upper, "SELECT VERSION()"):
		return pgFixtureResult{cols: []pgFixtureCol{{"version", pgtype.TextOID}}, rows: [][]any{{"PostgreSQL 16.4 (otto-fixture)"}}, tag: "SELECT 1"}
	case strings.HasPrefix(upper, "DELETE ") || strings.HasPrefix(upper, "INSERT ") || strings.HasPrefix(upper, "UPDATE "):
		p.writeHits.Add(1)
		return pgFixtureResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "25006", Message: "cannot execute write in a read-only transaction"}}
	case trimmed == "SELECT 1 LIMIT 3":
		p.queryHits.Add(1)
		return pgFixtureResult{
			cols: []pgFixtureCol{{"id", pgtype.Int8OID}, {"label", pgtype.TextOID}, {"active", pgtype.BoolOID}},
			rows: [][]any{{int64(9007199254740993), "alpha", true}, {int64(42), "beta", false}, {int64(43), "gamma", true}},
		}
	case trimmed == "SELECT 1 LIMIT 1001":
		p.queryHits.Add(1)
		if *lastTimeoutMS == 50 {
			return pgFixtureResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "57014", Message: "canceling statement due to statement timeout"}}
		}
		if p.holdNextRead.CompareAndSwap(true, false) {
			p.heldPID.Store(int32(pid))
			p.heldOnce.Do(func() { close(p.heldStarted) })
			select {
			case <-p.heldCanceled:
				return pgFixtureResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "57014", Message: "canceling statement due to user request"}}
			case <-time.After(5 * time.Second):
				return pgFixtureResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "57014", Message: "fixture cancel wait timed out"}}
			}
		}
		return pgFixtureResult{cols: []pgFixtureCol{{"id", pgtype.Int4OID}}, rows: [][]any{{int32(1)}}}
	default:
		return pgFixtureResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "XX000", Message: "unexpected postgres fixture SQL: " + trimmed}}
	}
}

func (p *syntheticPostgresPeer) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	backend := pgproto3.NewBackend(conn, conn)
	startup, err := backend.ReceiveStartupMessage()
	if err != nil {
		return
	}
	if _, ok := startup.(*pgproto3.SSLRequest); ok {
		_, _ = conn.Write([]byte{'N'})
		startup, err = backend.ReceiveStartupMessage()
		if err != nil {
			return
		}
	}
	if _, ok := startup.(*pgproto3.CancelRequest); ok {
		return
	}
	initial, ok := startup.(*pgproto3.StartupMessage)
	if !ok {
		return
	}
	if initial.Parameters["user"] != p.expectedUser || initial.Parameters["database"] != p.expectedDB {
		backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "28000", Message: "fixture user/database mismatch"})
		_ = backend.Flush()
		return
	}
	backend.Send(&pgproto3.AuthenticationCleartextPassword{})
	if backend.Flush() != nil {
		return
	}
	authMsg, err := backend.Receive()
	if err != nil {
		return
	}
	pw, ok := authMsg.(*pgproto3.PasswordMessage)
	if !ok || pw.Password != p.expectedSecret {
		backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "28P01", Message: "fixture password rejected"})
		_ = backend.Flush()
		return
	}
	p.authVerified.Add(1)
	pid := p.nextPID.Add(1) + 2000
	backend.Send(&pgproto3.AuthenticationOk{})
	for _, kv := range [][2]string{{"server_version", "16.4"}, {"client_encoding", "UTF8"}, {"DateStyle", "ISO, MDY"}, {"TimeZone", "UTC"}, {"integer_datetimes", "on"}} {
		backend.Send(&pgproto3.ParameterStatus{Name: kv[0], Value: kv[1]})
	}
	backend.Send(&pgproto3.BackendKeyData{ProcessID: pid, SecretKey: []byte{0, 0, 0, 99}})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if backend.Flush() != nil {
		return
	}

	prepared := map[string]string{}
	var pendingSQL string
	var pendingParams [][]byte
	var paramFormat int16
	var formats []int16
	var describe bool
	var lastTimeoutMS int
	txStatus := byte('I')
	failed := false
	for {
		msg, err := backend.Receive()
		if err != nil {
			return
		}
		switch m := msg.(type) {
		case *pgproto3.Terminate:
			return
		case *pgproto3.Query:
			out := p.handleSQL(m.String, pid, nil, pgtype.TextFormatCode, &lastTimeoutMS)
			upper := strings.ToUpper(strings.TrimSpace(m.String))
			if strings.HasPrefix(upper, "BEGIN") {
				txStatus = 'T'
			}
			if upper == "ROLLBACK" || upper == "COMMIT" {
				txStatus = 'I'
				lastTimeoutMS = 0
			}
			if !p.send(backend, out, nil, true) {
				return
			}
			if out.failure != nil && txStatus == 'T' {
				txStatus = 'E'
			}
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: txStatus})
			if backend.Flush() != nil {
				return
			}
		case *pgproto3.Parse:
			prepared[m.Name] = m.Query
			backend.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Bind:
			pendingSQL = prepared[m.PreparedStatement]
			paramFormat = pgtype.TextFormatCode
			if len(m.ParameterFormatCodes) != 0 {
				paramFormat = m.ParameterFormatCodes[0]
			}
			pendingParams = make([][]byte, len(m.Parameters))
			for i, raw := range m.Parameters {
				pendingParams[i] = append([]byte(nil), raw...)
			}
			formats = append([]int16(nil), m.ResultFormatCodes...)
			backend.Send(&pgproto3.BindComplete{})
		case *pgproto3.Describe:
			describe = true
		case *pgproto3.Execute:
			if failed {
				continue
			}
			out := p.handleSQL(pendingSQL, pid, pendingParams, paramFormat, &lastTimeoutMS)
			if !p.send(backend, out, formats, describe) {
				return
			}
			describe = false
			if out.failure != nil {
				failed = true
				if txStatus == 'T' {
					txStatus = 'E'
				}
			}
		case *pgproto3.Sync:
			failed = false
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: txStatus})
			if backend.Flush() != nil {
				return
			}
		case *pgproto3.Flush:
			if backend.Flush() != nil {
				return
			}
		case *pgproto3.Close:
			backend.Send(&pgproto3.CloseComplete{})
		}
	}
}

func TestIntegratedConnectorsSavedPostgresReadAndCancelNormalProof(t *testing.T) {
	t.Parallel()
	const expectedUser = "pg_reader"
	const expectedSecret = "fixture-pg-secret"
	const expectedDB = "ledger"

	peer := startSyntheticPostgresPeer(t, expectedUser, expectedSecret, expectedDB)

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.sqlWorkerStart = recordedPostgresSQLWorker(t)
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "pg-root", true)
	viewer, viewerToken := seedAccount(t, f, "pg-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors Postgres Read", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// Create saved PostgreSQL connection with SecretRef and Enforced default policy.
	createBody := fmt.Sprintf(`{"name":"Saved Postgres ReadOnly","kind":"postgres","params":{"host":"127.0.0.1","port":%d,"user":%q,"database":%q},"secret":%q,"read_only":true}`, peer.server.Port(), expectedUser, expectedDB, expectedSecret)
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), expectedSecret) {
		t.Fatalf("saved postgres connection disclosed raw secret: %s", w.Body.String())
	}
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if saved.ID == "" || saved.SecretRef == nil || !saved.ReadOnly {
		t.Fatalf("unexpected saved postgres metadata: %+v", saved)
	}
	pol, err := access.NewResourceAccessRepo(f.store).GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil || pol.Mode != access.Enforced {
		t.Fatalf("new saved postgres connection must default to enforced policy: %+v err=%v", pol, err)
	}

	base := "/api/v1/connections/" + saved.ID + "/db/"

	// Role checks block anonymous (401) and unauthorized viewer (404) before any PG dial.
	status(t, call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","read_only":true}`, "", nil), 401)
	status(t, call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","read_only":true}`, viewerToken, nil), 404)
	if peer.connections.Load() != 0 || peer.queryHits.Load() != 0 {
		t.Fatalf("unauthorized callers reached PG peer: conns=%d queries=%d", peer.connections.Load(), peer.queryHits.Load())
	}

	// Authorized read-only query returns typed result columns (INT8/TEXT/BOOL) and exact auto-limit.
	w = call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","max_rows":2,"node":"db:analytics","read_only":true}`, rootToken, nil)
	status(t, w, 200)
	var single struct {
		Columns []struct {
			Name     string  `json:"name"`
			TypeHint *string `json:"type_hint"`
		} `json:"columns"`
		Rows        [][]any `json:"rows"`
		Truncated   bool    `json:"truncated"`
		AutoLimited *uint64 `json:"auto_limited"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &single); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(single.Columns) != 3 || single.Columns[0].Name != "id" || single.Columns[0].TypeHint == nil || *single.Columns[0].TypeHint != "INT8" || single.Columns[1].Name != "label" || single.Columns[2].Name != "active" {
		t.Fatalf("unexpected postgres columns: %+v raw=%s", single.Columns, w.Body.String())
	}
	if len(single.Rows) != 2 || single.Rows[0][0] != "9007199254740993" || single.Rows[0][1] != "alpha" || single.Rows[0][2] != true || !single.Truncated || single.AutoLimited == nil || *single.AutoLimited != 2 {
		t.Fatalf("unexpected postgres rows/truncation: %+v raw=%s", single, w.Body.String())
	}
	if peer.authVerified.Load() < 1 || peer.readOnlyBegins.Load() != 1 || peer.writeHits.Load() != 0 {
		t.Fatalf("unexpected PG wire counters: auth=%d begins=%d writes=%d", peer.authVerified.Load(), peer.readOnlyBegins.Load(), peer.writeHits.Load())
	}

	// Read-only AST gate refuses DELETE and pg_terminate_backend before hitting PG wire.
	for _, stmt := range []string{"DELETE FROM t", "SELECT pg_terminate_backend(1)"} {
		w = call(t, handler, "POST", base+"query", fmt.Sprintf(`{"statement":%q,"read_only":true}`, stmt), rootToken, nil)
		status(t, w, 403)
		if !strings.Contains(w.Body.String(), "read_only:") {
			t.Fatalf("expected read_only refusal for %q: %s", stmt, w.Body.String())
		}
	}
	if peer.writeHits.Load() != 0 || peer.queryHits.Load() != 1 {
		t.Fatalf("refused statements touched PG peer: queries=%d writes=%d", peer.queryHits.Load(), peer.writeHits.Load())
	}

	// Timeout propagation: timeout_ms=50 emits SET LOCAL statement_timeout = 50 and surfaces 57014 error.
	w = call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","timeout_ms":50,"node":"db:analytics","read_only":true}`, rootToken, nil)
	if w.Code < 400 || !strings.Contains(w.Body.String(), "statement timeout") || peer.timeoutHits.Load() != 1 {
		t.Fatalf("expected PG timeout propagation: code=%d timeoutHits=%d body=%s", w.Code, peer.timeoutHits.Load(), w.Body.String())
	}

	// Live in-flight cancel via query_id + POST /db/cancel invokes pg_cancel_backend($1) for held PID.
	peer.holdNextRead.Store(true)
	queryDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		queryDone <- call(t, handler, "POST", base+"query", `{"statement":"SELECT 1","query_id":"pg-cancel-1","node":"db:analytics","read_only":true}`, rootToken, nil)
	}()
	select {
	case <-peer.heldStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("held postgres query never started")
	}

	// Unauthorized viewer cannot cancel owner's running query.
	status(t, call(t, handler, "POST", base+"cancel", `{"query_id":"pg-cancel-1"}`, viewerToken, nil), 404)

	// Authorized owner cancels query_id and receives cancelled status.
	cw := call(t, handler, "POST", base+"cancel", `{"query_id":"pg-cancel-1"}`, rootToken, nil)
	status(t, cw, 200)
	if !strings.Contains(cw.Body.String(), `"cancelled"`) {
		t.Fatalf("unexpected cancel response: %s", cw.Body.String())
	}
	select {
	case qResp := <-queryDone:
		if qResp.Code < 400 || !strings.Contains(qResp.Body.String(), "user request") {
			t.Fatalf("expected canceled query error: code=%d body=%s", qResp.Code, qResp.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled postgres query did not exit")
	}
	if peer.cancelHits.Load() != 1 {
		t.Fatalf("expected exactly 1 pg_cancel_backend call for held PID, got %d", peer.cancelHits.Load())
	}

	// Patch #7 merged history records PG queries for owner and hides from unauthorized viewer.
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "Saved Postgres ReadOnly") || !strings.Contains(w.Body.String(), "SELECT 1") {
		t.Fatalf("merged history missed recorded postgres read: %s", w.Body.String())
	}
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", viewerToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), "Saved Postgres ReadOnly") || !strings.Contains(w.Body.String(), `"skipped":1`) {
		t.Fatalf("unauthorized viewer leaked postgres history: %s", w.Body.String())
	}
}
