package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
)

type mysqlTestReply struct {
	ID        uint64          `json:"id"`
	Output    json.RawMessage `json:"output"`
	Error     *redisError     `json:"error"`
	Telemetry *struct {
		Outcome string `json:"outcome"`
	} `json:"telemetry"`
}

func TestMySQLCancelFrameClosesStatementAdmissionBeforeDispatch(t *testing.T) {
	worker := mysqlWorker{pending: make(map[uint64]*mysqlCall), active: make(map[uint64]*mysqlCall)}
	trackID := uint64(9)
	run := mysqlRequest{ID: 1, Operation: "run", Config: &mysqlConfig{}, TrackID: &trackID}
	active, _, err := worker.admit(run)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.finish(run, active)
	active.token.Set(model.QueryHandle{Kind: model.MysqlConnID, ID: 123})
	if !active.token.AdmitStatement() {
		t.Fatal("active query initially refused statement admission")
	}

	cancel := mysqlRequest{ID: 2, Operation: "query_cancel", TrackID: &trackID}
	control, _, err := worker.admit(cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.finish(cancel, control)
	if control.stop == nil || control.stop.handle == nil {
		t.Fatal("accepted cancellation did not retain the active checkout")
	}
	defer control.stop.release()
	if control.stop.handle.ID != 123 || active.token.AdmitStatement() {
		t.Fatal("accepted cancellation must pin the current session and reject the next statement")
	}
}

func TestMySQLWorkerRunsAndCancelsSavedProfileCommands(t *testing.T) {
	port, parserPath := os.Getenv("OTTO_TEST_MYSQL_PORT"), os.Getenv("OTTO_TEST_SQLAST_WORKER")
	if port == "" || parserPath == "" {
		t.Skip("set OTTO_TEST_MYSQL_PORT and OTTO_TEST_SQLAST_WORKER to run the isolated MariaDB worker fixture")
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		t.Fatalf("invalid fixture port %q", port)
	}
	parser, err := sqlast.NewClient(sqlast.ClientOptions{
		Executable: parserPath, RequestTimeout: 5 * time.Second, IdleTimeout: time.Minute, QueueCapacity: mysqlDataSlots,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer parser.Close()
	reqReader, reqWriter := io.Pipe()
	replyReader, replyWriter := io.Pipe()
	workerDone := make(chan error, 1)
	go func() {
		err := serveMySQLWithParser(reqReader, replyWriter, parser)
		replyWriter.CloseWithError(err)
		workerDone <- err
	}()
	t.Cleanup(func() {
		reqWriter.Close()
		replyReader.Close()
		select {
		case <-workerDone:
		case <-time.After(5 * time.Second):
			t.Error("worker did not stop")
		}
	})
	replies := make(chan mysqlTestReply)
	stopReader := make(chan struct{})
	defer close(stopReader)
	go func() {
		defer close(replies)
		scanner := bufio.NewScanner(replyReader)
		scanner.Buffer(make([]byte, 4096), mysqlReplyLimit)
		for scanner.Scan() {
			var reply mysqlTestReply
			if json.Unmarshal(scanner.Bytes(), &reply) != nil {
				return
			}
			select {
			case replies <- reply:
			case <-stopReader:
				return
			}
		}
	}()

	read := func() mysqlTestReply {
		t.Helper()
		select {
		case reply, ok := <-replies:
			if !ok {
				t.Fatal("MySQL worker unexpectedly closed")
			}
			return reply
		case <-time.After(5 * time.Second):
			t.Fatal("MySQL worker did not reply")
			return mysqlTestReply{}
		}
	}
	send := func(req mysqlRequest) {
		t.Helper()
		req.Version = protocolVersion
		frame, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reqWriter.Write(append(frame, '\n')); err != nil {
			t.Fatal(err)
		}
	}

	user, password, database := "root", "otto-isolated-mysql-fixture", "otto_fixture"
	cfg := &mysqlConfig{
		Host: "127.0.0.1", Port: uint16(number), User: &user, Password: &password,
		Database: &database, TLS: dbconfig.TLSConfig{Mode: dbconfig.Disabled},
	}
	send(mysqlRequest{ID: 1, Operation: "test", Config: cfg})
	test := read()
	var connected model.TestResult
	if test.ID != 1 || test.Error != nil || json.Unmarshal(test.Output, &connected) != nil || !connected.OK {
		t.Fatalf("could not authenticate to the isolated fixture: %+v %+v", test, connected)
	}

	table := fmt.Sprintf("pilot_wire_%d", time.Now().UnixNano())
	sampled := json.RawMessage(`{"traceparent":"00-12345678901234567890123456789012-1234567890123456-01"}`)
	sqlText := fmt.Sprintf("CREATE TABLE %s (n INT PRIMARY KEY) ENGINE=InnoDB; INSERT INTO %s VALUES (7); SELECT n FROM %s", table, table, table)
	send(mysqlRequest{ID: 2, Operation: "run", Config: cfg, Query: &model.QueryRequest{Statement: sqlText}, Telemetry: sampled})
	batch := read()
	var ran model.QueryResult
	if batch.ID != 2 || batch.Error != nil || json.Unmarshal(batch.Output, &ran) != nil || len(ran.MoreResults) != 2 {
		t.Fatalf("MySQL batch failed: %+v %s", batch, batch.Output)
	}
	if batch.Telemetry == nil || batch.Telemetry.Outcome != "ok" {
		t.Fatal("real MySQL operation did not return sampled timing")
	}

	nativeCfg := native.NewConfig()
	nativeCfg.User, nativeCfg.Passwd, nativeCfg.DBName = user, password, database
	nativeCfg.Net, nativeCfg.Addr = "tcp", net.JoinHostPort("127.0.0.1", port)
	db, err := sql.Open("mysql", nativeCfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lock, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	var locked int
	if err := lock.QueryRow(fmt.Sprintf("SELECT n FROM %s WHERE n=7 FOR UPDATE", table)).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	trackID := uint64(123)
	send(mysqlRequest{ID: 3, Operation: "run", Config: cfg, TrackID: &trackID,
		Query: &model.QueryRequest{Statement: fmt.Sprintf("UPDATE %s SET n=8 WHERE n=7; INSERT INTO %s VALUES (9)", table, table)}})
	probeCtx, cancelProbe := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelProbe()
	for {
		var blocked int
		err := db.QueryRowContext(probeCtx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID <> CONNECTION_ID() AND INFO LIKE ?", "UPDATE "+table+"%").Scan(&blocked)
		if err != nil {
			t.Fatalf("could not observe isolated long query: %v", err)
		}
		if blocked == 1 {
			break
		}
		select {
		case <-probeCtx.Done():
			t.Fatal("isolated query never blocked")
		case <-time.After(10 * time.Millisecond):
		}
	}
	send(mysqlRequest{ID: 4, Operation: "query_cancel", TrackID: &trackID})
	got := make(map[uint64]mysqlTestReply)
	for range 2 {
		frame := read()
		got[frame.ID] = frame
	}
	if ack, ok := got[4]; !ok || ack.Error != nil || string(ack.Output) != "true" {
		t.Fatalf("out-of-band cancellation failed: %+v", ack)
	}
	if interrupted, ok := got[3]; !ok || (interrupted.Error == nil && !strings.Contains(string(interrupted.Output), "\"errored\":true")) {
		t.Fatalf("running query did not report interruption: %+v %s", interrupted, interrupted.Output)
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	var count, sum int
	finalCtx, cancelFinal := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelFinal()
	if err := db.QueryRowContext(finalCtx, fmt.Sprintf("SELECT COUNT(*), SUM(n) FROM %s", table)).Scan(&count, &sum); err != nil || count != 1 || sum != 7 {
		t.Fatalf("the write must execute once and the cancelled batch must stop: count=%d sum=%d err=%v", count, sum, err)
	}

	// The regular DB console budget accepts these rows. The private worker
	// reply must not hit its smaller request-side size limit.
	send(mysqlRequest{ID: 5, Operation: "run", Config: cfg, Query: &model.QueryRequest{
		Statement: "WITH RECURSIVE nums AS (SELECT 1 AS i UNION ALL SELECT i+1 FROM nums WHERE i<18) SELECT REPEAT('x', 1000000) AS data FROM nums",
	}})
	large := read()
	var result model.QueryResult
	if large.ID != 5 || large.Error != nil || len(large.Output) <= 16*1024*1024 ||
		json.Unmarshal(large.Output, &result) != nil || len(result.Rows) != 18 {
		t.Fatalf("worker did not preserve the large console response: %d bytes, error=%v, %d rows", len(large.Output), large.Error, len(result.Rows))
	}

	send(mysqlRequest{ID: 6, Operation: "schema_root", Config: cfg})
	root := read()
	var schema mysqlSchemaRoot
	if root.Error != nil || json.Unmarshal(root.Output, &schema) != nil || len(schema.Nodes) == 0 ||
		schema.Nodes[0].ID != "db:"+database || schema.ServerVersion == nil || !strings.Contains(*schema.ServerVersion, "MariaDB") {
		t.Fatalf("unexpected schema root or inline version: %+v %s", root.Error, root.Output)
	}

	columnFilter := "N"
	path := [][2]string{{"db", database}, {"table", table}}
	send(mysqlRequest{ID: 7, Operation: "schema_children", Config: cfg, Path: path, Filter: &columnFilter})
	children := read()
	var nodes []model.SchemaNode
	if children.Error != nil || json.Unmarshal(children.Output, &nodes) != nil || len(nodes) != 1 ||
		nodes[0].ID != "db:"+database+"/table:"+table+"/column:n" || nodes[0].Detail == nil {
		t.Fatalf("unexpected filtered columns: %+v %s", children.Error, children.Output)
	}

	send(mysqlRequest{ID: 8, Operation: "object_detail", Config: cfg, Path: path, ApproxRowCount: true})
	object := read()
	var detail model.ObjectDetail
	if object.Error != nil || json.Unmarshal(object.Output, &detail) != nil || detail.Name != table ||
		detail.DDL == nil || !strings.Contains(*detail.DDL, "CREATE TABLE") || detail.RowCount == nil ||
		len(detail.PrimaryKey) != 1 || detail.PrimaryKey[0] != "n" {
		t.Fatalf("unexpected table detail: %+v %s", object.Error, object.Output)
	}

	send(mysqlRequest{ID: 9, Operation: "search_objects", Config: cfg, Search: &model.ObjectSearchReq{
		Q: strings.ToUpper(table), Schema: &database, Kinds: []string{"table"}, Limit: 1,
	}})
	search := read()
	var matches model.ObjectSearchResult
	if search.Error != nil || json.Unmarshal(search.Output, &matches) != nil || matches.Truncated || matches.Scanned != 1 ||
		len(matches.Hits) != 1 || matches.Hits[0].Name != table {
		t.Fatalf("unexpected object search result: %+v %s", search.Error, search.Output)
	}

	view := table + "_Écran"
	viewCtx, cancelView := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelView()
	if _, err := db.ExecContext(viewCtx, fmt.Sprintf("CREATE VIEW `%s` AS SELECT n FROM %s", view, table)); err != nil {
		t.Fatal(err)
	}
	accentedFilter := "éCRAN"
	send(mysqlRequest{ID: 10, Operation: "schema_children", Config: cfg,
		Path: [][2]string{{"db", database}, {"folder", "views"}}, Filter: &accentedFilter, Counts: true})
	views := read()
	var accentMatches []model.SchemaNode
	if views.Error != nil || json.Unmarshal(views.Output, &accentMatches) != nil {
		t.Fatalf("unexpected filtered views: %+v %s", views.Error, views.Output)
	}
	for _, match := range accentMatches {
		if match.Label == view && match.Kind == model.NodeView && match.Detail != nil && *match.Detail == "0" {
			return
		}
	}
	t.Fatalf("accented view absent from filtered catalog: %s", views.Output)
}
