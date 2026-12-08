package mysql

import (
	"context"
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func scriptParser(t *testing.T) *fixtureSyntax {
	t.Helper()
	p := newFixtureSyntax(t)
	raw, e := os.ReadFile("testdata/paging.json")
	if e != nil {
		t.Fatal(e)
	}
	p.raw[syntaxKey{sqlast.Generic, "SELECT * FROM t", true, false}] = json.RawMessage(raw)
	return p
}
func TestScriptRunnerKeepsHeldScopeAndPerStatementResults(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch q {
		case "SELECT CONNECTION_ID(), DATABASE()":
			_ = mysqlTextRows(c, []string{"CONNECTION_ID()", "DATABASE()"}, [][]*string{{ptr("91"), nil}})
			return true
		case "SELECT * FROM t LIMIT 2", "SELECT id FROM t LIMIT 2":
			_ = mysqlTextRows(c, []string{"id"}, textRows([]string{"one"}, []string{"two"}))
			return true
		case "SET @fixture=1":
			_ = mysqlWrite(c, 1, mysqlOK())
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	lease, e := p.lease(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer lease.Close()
	max := uint64(1)
	off := uint64(99)
	token := &model.CancelToken{}
	req := model.QueryRequest{Statement: "SELECT * FROM t; SET @fixture=1; SELECT id FROM t", MaxRows: &max, Offset: &off}
	result, e := runScript(context.Background(), scriptParser(t), lease, req.Statement, req, 1, nil, token, false, false)
	if e != nil {
		t.Fatal(e)
	}
	if len(result.Rows) != 1 || len(result.MoreResults) != 2 || !result.Truncated || result.Statement == nil || result.AutoLimited != nil {
		t.Fatalf("bad script result %#v", result)
	}
	if result.MoreResults[0].RowsAffected == nil || len(result.MoreResults[1].Rows) != 1 {
		t.Fatalf("lost command/rows %#v", result.MoreResults)
	}
	if token.Handle() == nil || token.Handle().ID != 91 {
		t.Fatal(token.Handle())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.queries {
		if strings.Contains(q, "OFFSET") {
			t.Fatal("batch applied offset", q)
		}
	}
}

func TestGovernedReadUsesNativeReadOnlyTransactionAndRollback(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch q {
		case "SELECT CONNECTION_ID(), DATABASE()":
			_ = mysqlTextRows(c, []string{"CONNECTION_ID()", "DATABASE()"}, [][]*string{{ptr("92"), nil}})
			return true
		case "SELECT * FROM t LIMIT 2":
			_ = mysqlTextRows(c, []string{"id"}, textRows([]string{"one"}))
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	lease, e := p.lease(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer lease.Close()
	n := uint64(1)
	result, e := governedRead(context.Background(), scriptParser(t), lease, cfg, model.QueryRequest{Statement: "SELECT * FROM t", MaxRows: &n}, nil)
	if e != nil || len(result.Rows) != 1 || result.AutoLimited == nil || *result.AutoLimited != 1 {
		t.Fatal(result, e)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	transaction, rollback := false, false
	for _, q := range f.queries {
		transaction = transaction || q == "START TRANSACTION READ ONLY"
		rollback = rollback || q == "ROLLBACK"
	}
	if !transaction || !rollback {
		t.Fatal("source read-only transaction boundaries missing", f.queries)
	}
}

func TestTrackedTimeoutKillsHeldConnectionAndReapsExecution(t *testing.T) {
	started := make(chan struct{})
	killed := make(chan struct{})
	var once sync.Once
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch q {
		case "SELECT CONNECTION_ID(), DATABASE()":
			_ = mysqlTextRows(c, []string{"CONNECTION_ID()", "DATABASE()"}, [][]*string{{ptr("93"), nil}})
			return true
		case "SELECT * FROM t LIMIT 1001":
			once.Do(func() { close(started) })
			<-killed
			_ = mysqlWrite(c, 1, mysqlError(1317, "70100", "fixture interrupted"))
			return true
		case "KILL QUERY 93":
			close(killed)
			_ = mysqlWrite(c, 1, mysqlOK())
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	timeout := uint64(50)
	result, e := p.runTracked(context.Background(), scriptParser(t), cfg, model.QueryRequest{Statement: "SELECT * FROM t", TimeoutMS: &timeout}, &model.CancelToken{})
	if e == nil || !strings.Contains(e.Error(), "mysql query timed out") {
		t.Fatal(result, e)
	}
	select {
	case <-started:
	default:
		t.Fatal("fixture did not execute")
	}
	select {
	case <-killed:
	default:
		t.Fatal("timeout did not kill captured connection")
	}
}

func TestTimeoutStopsBatchWhileNativeCancelIsInFlight(t *testing.T) {
	first := make(chan struct{})
	killReceived := make(chan struct{})
	releaseKill := make(chan struct{})
	next := make(chan struct{})
	var releaseOnce sync.Once
	unblockKill := func() { releaseOnce.Do(func() { close(releaseKill) }) }
	defer unblockKill()

	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch q {
		case "SELECT CONNECTION_ID(), DATABASE()":
			_ = mysqlTextRows(c, []string{"CONNECTION_ID()", "DATABASE()"}, [][]*string{{ptr("93"), nil}})
		case "SELECT * FROM t LIMIT 1001":
			close(first)
			<-killReceived
			// The running query succeeded just as the independent
			// cancellation connection reached the server.
			_ = mysqlTextRows(c, []string{"id"}, textRows([]string{"one"}))
		case "KILL QUERY 93":
			close(killReceived)
			<-releaseKill
			_ = mysqlWrite(c, 1, mysqlOK())
		case "SET @fixture=1":
			close(next)
			_ = mysqlWrite(c, 1, mysqlOK())
		default:
			return false
		}
		return true
	})
	cfg := fixtureConfig(f)
	pool := newPoolManager()
	defer pool.Close(context.Background(), cfg.CacheKey())
	parser := scriptParser(t)
	const batch = "SELECT * FROM t; SET @fixture=1"
	for _, dialect := range []sqlast.Dialect{sqlast.Mysql, sqlast.Generic} {
		parser.overrides[syntaxKey{dialect, batch, false, true}] = &sqlast.Tokens{ParserVersion: sqlast.ParserVersion}
	}
	timeout := uint64(200)
	token := &model.CancelToken{}
	done := make(chan error, 1)
	go func() {
		_, err := pool.runTracked(context.Background(), parser, cfg, model.QueryRequest{Statement: batch, TimeoutMS: &timeout}, token)
		done <- err
	}()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	select {
	case <-first:
	case err := <-done:
		t.Fatalf("batch stopped before sending its first statement: %v", err)
	case <-timer.C:
		t.Fatal("first statement did not reach MySQL")
	}
	select {
	case <-killReceived:
	case <-timer.C:
		t.Fatal("native KILL QUERY did not reach MySQL")
	}

	// Keep the KILL acknowledgement pending until the query starts returning
	// its held checkout. The remaining statement must never reach the server.
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		handle, release := token.PinHandle()
		release()
		if handle == nil {
			break
		}
		select {
		case <-next:
			t.Fatal("MySQL received the next statement after KILL was dispatched")
		case <-tick.C:
		case <-timer.C:
			t.Fatal("execution did not reach checkout retirement")
		}
	}
	unblockKill()
	select {
	case <-next:
		t.Fatal("MySQL received the next statement after KILL was dispatched")
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "mysql query timed out") {
			t.Fatalf("expected the timeout result, got %v", err)
		}
	case <-timer.C:
		t.Fatal("timed-out execution did not stop")
	}
}

func TestLocalFileCapabilityLivesOnlyOnPrivateRequestPool(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil)
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	lease, e := p.lease(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer lease.Close()
	if f.clientCaps.Load()&128 != 0 {
		t.Fatal("shared pool advertised file capability")
	}
	private, e := localFileLease(lease.owner)
	if e != nil {
		t.Fatal(e)
	}
	defer private.Close()
	if e = private.DB.PingContext(context.Background()); e != nil {
		t.Fatal(e)
	}
	if f.clientCaps.Load()&128 == 0 {
		t.Fatal("private request did not advertise source opt-in")
	}
	if lease.DB == private.DB || private.DB.Stats().MaxOpenConnections != 1 {
		t.Fatal("local authority reused shared pool")
	}
}
