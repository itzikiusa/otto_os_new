package mysql

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"path/filepath"
	"testing"
)

func TestCompleteDriverFacadeRunsNativeAndDetachesOnlyCapturedGeneration(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		switch q {
		case "SELECT CONNECTION_ID(), DATABASE()":
			_ = mysqlTextRows(c, []string{"CONNECTION_ID()", "DATABASE()"}, [][]*string{{ptr("95"), nil}})
			return true
		case "SELECT * FROM t LIMIT 1001":
			_ = mysqlTextRows(c, []string{"value"}, textRows([]string{"native"}))
			return true
		case "SELECT CAST(schema_name AS CHAR) FROM information_schema.schemata ORDER BY schema_name":
			_ = mysqlTextRows(c, []string{"schema_name"}, textRows([]string{"fixture"}))
			return true
		}
		return false
	})
	d, e := New(scriptParser(t))
	if e != nil {
		t.Fatal(e)
	}
	var complete model.Driver = d
	cfg := fixtureConfig(f)
	defer complete.Close(context.Background(), cfg.CacheKey())
	if complete.Engine() != model.Mysql || !complete.Capabilities().Cancel || complete.Capabilities().Transactions {
		t.Fatal(complete.Capabilities())
	}
	r, e := complete.Run(context.Background(), cfg, model.QueryRequest{Statement: "SELECT * FROM t"})
	if e != nil || r.Rows[0][0] != "native" {
		t.Fatal(r, e)
	}
	c, e := complete.Completion(context.Background(), cfg, model.CompletionContext{Prefix: "USE fi"})
	if e != nil || len(c.Items) == 0 || complete.CachedCompletionSnapshot(cfg, "") == nil {
		t.Fatal(c, e)
	}
	complete.InvalidateCompletionCache(context.Background(), cfg)
	if complete.CachedCompletionSnapshot(cfg, "") != nil {
		t.Fatal("stale completion retained")
	}
	captured := complete.Detach(cfg.CacheKey())
	if captured == nil {
		t.Fatal("missing captured generation")
	}
	_, e = complete.Test(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	before := f.connections.Load()
	captured.Close(context.Background(), cfg.CacheKey())
	r, e = complete.Run(context.Background(), cfg, model.QueryRequest{Statement: "SELECT * FROM t"})
	if e != nil || len(r.Rows) != 1 || f.connections.Load() != before {
		t.Fatal("old detach closed replacement", e, before, f.connections.Load())
	}
	if _, _, e = complete.ImportRows(context.Background(), cfg, "t", nil, nil, 0, nil); e == nil {
		t.Fatal("invented source import support")
	}
}
func TestDriverConstructorRequiresPinnedParser(t *testing.T) {
	if _, e := New(nil); e == nil {
		t.Fatal("missing syntax dependency silently accepted")
	}
}

func TestPublicRunUsesPrivateOneShotLiteralFileAuthority(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.csv")
	data := []byte("one,two\n")
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	statement := "LOAD DATA LOCAL INFILE '" + path + "' INTO TABLE t"
	received := make(chan []byte, 1)
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q == "SELECT CONNECTION_ID(), DATABASE()" {
			_ = mysqlTextRows(c, []string{"id", "db"}, [][]*string{{ptr("96"), nil}})
			return true
		}
		if q != statement {
			return false
		}
		if e := mysqlWrite(c, 1, append([]byte{251}, []byte(path)...)); e != nil {
			return true
		}
		var got []byte
		var seq byte
		for {
			chunk, s, e := mysqlRead(c)
			if e != nil {
				return true
			}
			seq = s
			if len(chunk) == 0 {
				break
			}
			got = append(got, chunk...)
		}
		received <- got
		_ = mysqlWrite(c, seq+1, mysqlOK())
		return true
	})
	parser := scriptParser(t)
	parser.addLiteralFixture(t, statement, path)
	d, e := New(parser)
	if e != nil {
		t.Fatal(e)
	}
	cfg := fixtureConfig(f)
	defer d.Close(context.Background(), cfg.CacheKey())
	// The native preflight must reject before even opening the shared pool.
	if _, e = d.Run(context.Background(), cfg, model.QueryRequest{Statement: statement}); e == nil || f.connections.Load() != 0 {
		t.Fatal("ungranted file request dialed", e, f.connections.Load())
	}
	cfg.Params["__mysql_local_infile_authorized"] = json.RawMessage("true")
	r, e := d.Run(context.Background(), cfg, model.QueryRequest{Statement: statement})
	if e != nil || r.RowsAffected == nil {
		t.Fatal(r, e)
	}
	select {
	case got := <-received:
		if !bytes.Equal(got, data) {
			t.Fatal("literal bytes changed")
		}
	default:
		t.Fatal("native file exchange did not complete")
	}
	if f.connections.Load() != 2 {
		t.Fatal("expected source base+request-owned pool", f.connections.Load())
	}
}
