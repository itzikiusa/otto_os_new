package mysql

import (
	"context"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestScopedSessionSetsDatabaseAndCapturesNativeCancelID(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q == "USE `shop`; SELECT CONNECTION_ID(), DATABASE()" {
			_ = mysqlTextRows(c, []string{"CONNECTION_ID()", "DATABASE()"}, textRows([]string{"64", "shop"}))
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	lease, e := p.lease(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer lease.Close()
	defer p.Close(context.Background(), cfg.CacheKey())
	token := &model.CancelToken{}
	db := "shop"
	session, e := acquireScoped(context.Background(), lease, &db, token)
	if e != nil {
		t.Fatal(e)
	}
	defer session.Close()
	h := token.Handle()
	if h == nil || h.ID != 64 || h.Kind != model.MysqlConnID {
		t.Fatal(h)
	}
}
func TestUnscopedSessionRetiresStickyDatabaseWithoutLeakingScope(t *testing.T) {
	var mu sync.Mutex
	defaults := map[net.Conn]*string{}
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		mu.Lock()
		defer mu.Unlock()
		if q == "USE `sticky`" {
			v := "sticky"
			defaults[c] = &v
			_ = mysqlWrite(c, 1, mysqlOK())
			return true
		}
		if q == "SELECT CONNECTION_ID(), DATABASE()" {
			_ = mysqlTextRows(c, []string{"CONNECTION_ID()", "DATABASE()"}, [][]*string{{ptr("65"), defaults[c]}})
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	lease, e := p.lease(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer lease.Close()
	defer p.Close(context.Background(), cfg.CacheKey())
	if _, e = lease.DB.ExecContext(context.Background(), "USE `sticky`"); e != nil {
		t.Fatal(e)
	}
	s, e := acquireScoped(context.Background(), lease, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	if f.connections.Load() < 2 {
		t.Fatal("sticky default DB reused for unscoped request")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.queries {
		if strings.HasPrefix(q, "USE ") && q != "USE `sticky`" {
			t.Fatal("unscoped request silently selected an arbitrary database", q)
		}
	}
}

func TestNativePoolAcquireQueueHasBoundedWait(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil)
	cfg := fixtureConfig(f)
	p := newPoolManager()
	ctx := context.Background()
	lease, e := p.lease(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer lease.Close()
	defer p.Close(ctx, cfg.CacheKey())
	lease.DB.SetMaxOpenConns(1)
	held, e := lease.DB.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	started := time.Now()
	_, e = acquireConn(ctx, lease, 20*time.Millisecond)
	if e == nil || !strings.Contains(e.Error(), "busy") || time.Since(started) > time.Second {
		t.Fatal("native acquire queue did not apply source bound", e)
	}
}
