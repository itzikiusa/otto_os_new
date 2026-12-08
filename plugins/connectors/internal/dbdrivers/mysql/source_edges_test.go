package mysql

import (
	"context"
	"database/sql/driver"
	"encoding/binary"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"testing"
)

func TestNativePrivilegeCountsRejectNullAndMalformedValues(t *testing.T) {
	for _, count := range []*string{nil, ptr("not-an-integer")} {
		f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
			if q == "SHOW GRANTS" {
				_ = mysqlTextRows(c, []string{"grants"}, textRows([]string{"GRANT SELECT, SHOW VIEW ON `fixture`.* TO `reader`@`%`"}))
				return true
			}
			if q == "SELECT COUNT(*) FROM information_schema.views WHERE security_type <> 'INVOKER'" {
				_ = mysqlTextRows(c, []string{"count"}, [][]*string{{count}})
				return true
			}
			return false
		})
		cfg := fixtureConfig(f)
		p := newPoolManager()
		_, e := newCatalog(p).nativeGrants(context.Background(), cfg)
		p.Close(context.Background(), cfg.CacheKey())
		if e == nil {
			t.Fatal("uninspectable native privileges accepted", count)
		}
	}
}
func TestRawBudgetFallbackUsesSourceWireLength(t *testing.T) {
	for _, typ := range []string{"YEAR", "BIT", "SET", "GEOMETRY", "future"} {
		if got := rawRowCost([]driver.Value{[]byte("abc")}, []string{typ}); got != 8 {
			t.Fatal(typ, got)
		}
	}
}
func TestConnectionIDStringTrimsSourceWhitespace(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q == "SELECT CONNECTION_ID(), DATABASE()" {
			_ = mysqlTextRows(c, []string{"id", "db"}, [][]*string{{ptr(" 97 "), nil}})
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
	token := &model.CancelToken{}
	s, e := acquireScoped(context.Background(), lease, nil, token)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if token.Handle() == nil || token.Handle().ID != 97 {
		t.Fatal("trimmed source connection ID lost", token.Handle())
	}
}

func TestNativeByteBudgetUsesOriginalYearAndIntegerWireLengths(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q != "SELECT wire_budget" {
			return false
		}
		packets := [][]byte{{2}}
		for _, field := range []struct {
			name  string
			typ   byte
			flags uint16
		}{{"y", 13, 32}, {"n", 3, 0}} {
			var col []byte
			for _, s := range []string{"def", "", "", "", field.name, ""} {
				col = append(col, mysqlString(s)...)
			}
			col = append(col, 12, 63, 0, 64, 0, 0, 0, field.typ)
			col = binary.LittleEndian.AppendUint16(col, field.flags)
			col = append(col, 0, 0, 0)
			packets = append(packets, col)
		}
		packets = append(packets, []byte{254, 0, 0, 2, 0})
		for i := 0; i < 2; i++ {
			row := mysqlString("2026")
			row = append(row, mysqlString(strings.Repeat("0", 30)+"1")...)
			packets = append(packets, row)
		}
		packets = append(packets, []byte{254, 0, 0, 2, 0})
		for i, p := range packets {
			_ = mysqlWrite(c, byte(i+1), p)
		}
		return true
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	lease, e := p.lease(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer lease.Close()
	conn, e := lease.DB.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	var r model.QueryResult
	// Source YEAR fallback costs raw4, integer costs raw31, plus8 row overhead.
	// Two rows therefore cost86; the client-parsed estimates would cost80.
	e = conn.Raw(func(raw any) error {
		var e error
		r, _, e = nativeExecute(context.Background(), raw, "SELECT wire_budget", 10, false, false, model.NewByteBudget(80))
		return e
	})
	if e != nil || len(r.Rows) != 1 || !r.Truncated || r.TruncatedReason == nil || *r.TruncatedReason != model.TruncatedBytes {
		t.Fatal("source raw wire budget lost", r, e)
	}
}
