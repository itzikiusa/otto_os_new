package mysql

import (
	"context"
	"crypto/tls"
	"database/sql/driver"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/testwire"
	"io"
	"net"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These fixture packets implement real MySQL handshake/COM_QUERY framing. They
// accept only generated test credentials and never dial a database target.
type mysqlFixture struct {
	server                   *testwire.Server
	mu                       sync.Mutex
	queries                  []string
	prepared                 []string
	closedPrepared           int
	connections              atomic.Int32
	clientCaps               atomic.Uint32
	rejectAuth, failCombined bool
	cert                     *tls.Certificate
	respond                  func(net.Conn, string) bool
}

func newMySQLFixture(t *testing.T, authFail, combinedFail bool, cert *tls.Certificate, hooks ...func(net.Conn, string) bool) *mysqlFixture {
	f := &mysqlFixture{rejectAuth: authFail, failCombined: combinedFail, cert: cert}
	if len(hooks) > 0 {
		f.respond = hooks[0]
	}
	f.server = testwire.Listen(t, func(raw net.Conn) { f.connections.Add(1); f.serve(raw) })
	return f
}
func (f *mysqlFixture) serve(raw net.Conn) {
	defer raw.Close()
	var c net.Conn = raw
	caps := uint32(1 | 2 | 4 | 128 | 512 | 8192 | 32768 | 65536 | 131072 | 524288 | 1048576 | 2097152)
	if f.cert != nil {
		caps |= 2048
	}
	hello := []byte{10}
	hello = append(hello, []byte("8.0.36-otto-fixture\x00")...)
	hello = binary.LittleEndian.AppendUint32(hello, 1)
	hello = append(hello, []byte("12345678\x00")...)
	hello = binary.LittleEndian.AppendUint16(hello, uint16(caps))
	hello = append(hello, 45)
	hello = binary.LittleEndian.AppendUint16(hello, 2)
	hello = binary.LittleEndian.AppendUint16(hello, uint16(caps>>16))
	hello = append(hello, 21)
	hello = append(hello, make([]byte, 10)...)
	hello = append(hello, []byte("abcdefghijkl\x00mysql_native_password\x00")...)
	if mysqlWrite(c, 0, hello) != nil {
		return
	}
	auth, seq, e := mysqlRead(c)
	if e != nil {
		return
	}
	if len(auth) >= 4 {
		f.clientCaps.Store(binary.LittleEndian.Uint32(auth[:4]))
	}
	if len(auth) == 32 && f.cert != nil {
		secure := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{*f.cert}, MinVersion: tls.VersionTLS12})
		if secure.Handshake() != nil {
			return
		}
		c = secure
		_, seq, e = mysqlRead(c)
		if e != nil {
			return
		}
	}
	if f.rejectAuth {
		_ = mysqlWrite(c, seq+1, mysqlError(1045, "28000", "fixture access denied"))
		return
	}
	if mysqlWrite(c, seq+1, mysqlOK()) != nil {
		return
	}
	var prepared string
	for {
		p, _, e := mysqlRead(c)
		if e != nil || len(p) == 0 {
			return
		}
		switch p[0] {
		case 1:
			return
		case 14:
			if mysqlWrite(c, 1, mysqlOK()) != nil {
				return
			}
		case 22: // COM_STMT_PREPARE, one result column and no parameters.
			prepared = string(p[1:])
			f.mu.Lock()
			f.prepared = append(f.prepared, prepared)
			f.mu.Unlock()
			if mysqlWrite(c, 1, []byte{0, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0}) != nil ||
				mysqlWrite(c, 2, mysqlFixtureColumn("EXPLAIN")) != nil || mysqlWrite(c, 3, []byte{254, 0, 0, 2, 0}) != nil {
				return
			}
		case 23: // COM_STMT_EXECUTE.
			f.mu.Lock()
			f.queries = append(f.queries, prepared)
			f.mu.Unlock()
			if prepared == "" || f.respond == nil || !f.respond(c, prepared) {
				_ = mysqlWrite(c, 1, mysqlError(1243, "HY000", "fixture prepared statement was not found"))
				return
			}
		case 25: // COM_STMT_CLOSE has no reply.
			f.mu.Lock()
			f.closedPrepared++
			f.mu.Unlock()
			prepared = ""
		case 3:
			q := string(p[1:])
			f.mu.Lock()
			f.queries = append(f.queries, q)
			f.mu.Unlock()
			if f.failCombined && strings.Contains(q, "SET time_zone") && strings.Contains(q, "information_schema_stats_expiry") {
				if mysqlWrite(c, 1, mysqlError(1193, "HY000", "fixture combined setting unavailable")) != nil {
					return
				}
				continue
			}
			if f.respond != nil && f.respond(c, q) {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(q), "SELECT VERSION()") {
				if mysqlVersion(c, "8.0.36-fixture") != nil {
					return
				}
			} else {
				if mysqlWrite(c, 1, mysqlOK()) != nil {
					return
				}
			}
		default:
			_ = mysqlWrite(c, 1, mysqlError(1047, "08S01", fmt.Sprintf("unsupported fixture command %d", p[0])))
			return
		}
	}
}
func mysqlRead(r io.Reader) ([]byte, byte, error) {
	h := make([]byte, 4)
	if _, e := io.ReadFull(r, h); e != nil {
		return nil, 0, e
	}
	n := int(h[0]) | int(h[1])<<8 | int(h[2])<<16
	if n > 1024*1024 {
		return nil, 0, fmt.Errorf("oversize fixture packet")
	}
	p := make([]byte, n)
	_, e := io.ReadFull(r, p)
	return p, h[3], e
}
func mysqlWrite(w io.Writer, seq byte, p []byte) error {
	h := []byte{byte(len(p)), byte(len(p) >> 8), byte(len(p) >> 16), seq}
	if _, e := w.Write(h); e != nil {
		return e
	}
	_, e := w.Write(p)
	return e
}
func mysqlOK() []byte { return []byte{0, 0, 0, 2, 0, 0, 0} }
func mysqlError(n uint16, state, msg string) []byte {
	b := []byte{255, byte(n), byte(n >> 8), '#'}
	b = append(b, []byte(state)...)
	return append(b, []byte(msg)...)
}
func mysqlString(v string) []byte {
	n := uint64(len(v))
	var head []byte
	switch {
	case n < 251:
		head = []byte{byte(n)}
	case n < 1<<16:
		head = []byte{252, byte(n), byte(n >> 8)}
	case n < 1<<24:
		head = []byte{253, byte(n), byte(n >> 8), byte(n >> 16)}
	default:
		head = binary.LittleEndian.AppendUint64([]byte{254}, n)
	}
	return append(head, []byte(v)...)
}
func mysqlVersion(w io.Writer, version string) error {
	col := []byte{}
	for _, s := range []string{"def", "", "", "", "VERSION()", ""} {
		col = append(col, mysqlString(s)...)
	}
	col = append(col, 12, 45, 0, 128, 0, 0, 0, 253, 0, 0, 0, 0, 0)
	packets := [][]byte{{1}, col, {254, 0, 0, 2, 0}, mysqlString(version), {254, 0, 0, 2, 0}}
	for i, p := range packets {
		if e := mysqlWrite(w, byte(i+1), p); e != nil {
			return e
		}
	}
	return nil
}
func fixtureConfig(f *mysqlFixture) model.Config {
	return model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Mysql, Host: "127.0.0.1", Port: f.server.Port(), Params: map[string]json.RawMessage{}, TLS: dbconfig.TLSConfig{Mode: dbconfig.Disabled}})
}
func TestNativeProbeUsesRealWireAndReusesOwnedPool(t *testing.T) {
	f := newMySQLFixture(t, false, true, nil)
	c := fixtureConfig(f)
	p := newPoolManager()
	t.Cleanup(func() { p.Close(context.Background(), c.CacheKey()) })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		r, e := p.Test(ctx, c)
		if e != nil || !r.OK || r.ServerVersion == nil || *r.ServerVersion != "8.0.36-fixture" || r.LatencyMS == nil {
			t.Fatal(r, e)
		}
	}
	if f.connections.Load() != 1 {
		t.Fatal("native pool was not reused", f.connections.Load())
	}
	f.mu.Lock()
	queries := append([]string{}, f.queries...)
	f.mu.Unlock()
	var fallbackTZ, fallbackStats bool
	for _, q := range queries {
		fallbackTZ = fallbackTZ || q == "SET time_zone = '+00:00'"
		fallbackStats = fallbackStats || q == "SET SESSION information_schema_stats_expiry = 86400"
	}
	if !fallbackTZ || !fallbackStats {
		t.Fatal("best-effort combined setting fallback missing", queries)
	}
}
func TestNativeProbeAuthFailureIsInlineSourceResult(t *testing.T) {
	f := newMySQLFixture(t, true, false, nil)
	c := fixtureConfig(f)
	p := newPoolManager()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r, e := p.Test(ctx, c)
	if e != nil || r.OK || r.LatencyMS != nil || r.ServerVersion != nil || !strings.Contains(r.Message, "fixture access denied") {
		t.Fatal(r, e)
	}
}
func TestNativeTLSChainAndIdentitySourceDistinction(t *testing.T) {
	cert, _ := testwire.Certificate(t, "different.fixture")
	f := newMySQLFixture(t, false, false, &cert)
	c := fixtureConfig(f)
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}))
	c.TLS = dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: true, CACert: &ca}
	p := newPoolManager()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r, e := p.Test(ctx, c)
	if e != nil || r.OK {
		t.Fatal("wrong hostname passed direct verifyidentity", r, e)
	}
	c.Params["__tunnel_host"] = json.RawMessage(`"different.fixture"`)
	t.Cleanup(func() { p.Close(context.Background(), c.CacheKey()) })
	r, e = p.Test(ctx, c)
	if e != nil || !r.OK {
		t.Fatal("source tunneled chain verification failed", r, e)
	}
}

func TestSharedPoolsDoNotAdvertiseLocalFileAuthority(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil)
	c := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), c.CacheKey())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r, e := p.Test(ctx, c)
	if e != nil || !r.OK {
		t.Fatal(r, e)
	}
	if f.clientCaps.Load()&128 != 0 {
		t.Fatal("ordinary pool advertised source-disabled LOCAL_FILES authority")
	}
}

func TestNativeResultSnapshotsPreserveAcknowledgementIndexesAndLateFailure(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q != "CALL fixture_multi()" {
			return false
		}
		var col []byte
		for _, s := range []string{"def", "", "", "", "value", ""} {
			col = append(col, mysqlString(s)...)
		}
		col = append(col, 12, 45, 0, 128, 0, 0, 0, 253, 0, 0, 0, 0, 0)
		packets := [][]byte{{0, 3, 0, 10, 0, 0, 0}, {1}, col, {254, 0, 0, 10, 0}, mysqlString("42"), {254, 0, 0, 10, 0}, {0, 4, 0, 10, 0, 0, 0}, mysqlError(1644, "45000", "fixture late routine error")}
		for i, p := range packets {
			if mysqlWrite(c, byte(i+1), p) != nil {
				return true
			}
		}
		return true
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	t.Cleanup(func() { p.Close(context.Background(), cfg.CacheKey()) })
	ctx := context.Background()
	db, e := p.pool(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	conn, e := db.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	e = conn.Raw(func(raw any) error {
		rows, e := raw.(driver.QueryerContext).QueryContext(ctx, "CALL fixture_multi()", nil)
		if e != nil {
			return e
		}
		defer rows.Close()
		snapper, ok := raw.(interface{ CurrentResult() native.Result })
		if !ok {
			return fmt.Errorf("native client exposes no current result snapshot for skipped acknowledgements")
		}
		before := snapper.CurrentResult()
		if got := before.AllRowsAffected(); !reflect.DeepEqual(got, []int64{3, 0}) {
			return fmt.Errorf("initial ACK/rowset indexes %v", got)
		}
		vals := make([]driver.Value, 1)
		if e = rows.Next(vals); e != nil {
			return e
		}
		if string(vals[0].([]byte)) != "42" {
			return fmt.Errorf("fixture value lost")
		}
		if e = rows.Next(vals); e != io.EOF {
			return fmt.Errorf("expected row boundary: %v", e)
		}
		e = rows.(driver.RowsNextResultSet).NextResultSet()
		if e == nil || !strings.Contains(e.Error(), "fixture late routine error") {
			return fmt.Errorf("late native error lost: %v", e)
		}
		// The final zero is an uncompleted failed-header slot, not an ACK. Engine
		// reconstruction must exclude it, while retaining the preceding ACK4.
		if got := snapper.CurrentResult().AllRowsAffected(); !reflect.DeepEqual(got, []int64{3, 0, 4, 0}) {
			return fmt.Errorf("late ACK/error indexes %v", got)
		}
		if got := before.AllRowsAffected(); !reflect.DeepEqual(got, []int64{3, 0}) {
			return fmt.Errorf("snapshot shared mutable native slices: %v", got)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
}
