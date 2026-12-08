package mysql

import (
	"context"
	"database/sql/driver"
	"encoding/binary"
	"encoding/json"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"testing"
)

func TestNativeReadMetadataTypedRowsAndNonDrainingRowCap(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q == "SELECT fixture_rows" {
			_ = mysqlTextRows(c, []string{"value"}, textRows([]string{"one"}, []string{"two"}, []string{"three"}))
			return true
		}
		if q == "SELECT fixture_empty" {
			_ = mysqlTextRows(c, []string{"value"}, nil)
			return true
		}
		return false
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
	ctx := context.Background()
	db, e := p.pool(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	for _, empty := range []bool{false, true} {
		conn, e := db.Conn(ctx)
		if e != nil {
			t.Fatal(e)
		}
		query := "SELECT fixture_rows"
		if empty {
			query = "SELECT fixture_empty"
		}
		var result model.QueryResult
		var unread bool
		e = conn.Raw(func(raw any) error {
			var e error
			result, unread, e = nativeExecute(ctx, raw, query, 1, false, false, model.DefaultByteBudget())
			if unread {
				return driver.ErrBadConn
			}
			return e
		})
		conn.Close()
		if unread && e == driver.ErrBadConn {
			e = nil
		}
		if e != nil || len(result.Columns) != 1 || result.Columns[0].Name != "value" {
			t.Fatal(result, e)
		}
		if empty {
			if len(result.Rows) != 0 || result.Truncated || unread {
				t.Fatal(result, unread)
			}
		} else if len(result.Rows) != 1 || result.Rows[0][0] != "one" || !result.Truncated || !unread {
			t.Fatal(result, unread)
		}
	}
}
func TestNativeBoundedProbeDrainsOnlySmallTailAndKeepsSession(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q != "SELECT fixture_rows LIMIT 2" {
			return false
		}
		_ = mysqlTextRows(c, []string{"value"}, textRows([]string{"one"}, []string{"two"}))
		return true
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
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
	var result model.QueryResult
	var unread bool
	e = conn.Raw(func(raw any) error {
		var e error
		result, unread, e = nativeExecute(ctx, raw, "SELECT fixture_rows LIMIT 2", 1, true, false, model.DefaultByteBudget())
		return e
	})
	if e != nil || !result.Truncated || unread || len(result.Rows) != 1 {
		t.Fatal(result, unread, e)
	}
	if _, e = conn.ExecContext(ctx, "SET @fixture_alive=1"); e != nil {
		t.Fatal("bounded cap unnecessarily retired session", e)
	}
}

func TestNativeCommandRetainsAcknowledgementsAndLateFailure(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q != "CALL fixture_multi()" {
			return false
		}
		var col []byte
		for _, s := range []string{"def", "", "", "", "value", ""} {
			col = append(col, mysqlString(s)...)
		}
		col = append(col, 12, 45, 0, 128, 0, 0, 0, 253, 0, 0, 0, 0, 0)
		packets := [][]byte{{0, 3, 0, 10, 0, 0, 0}, {1}, col, {254, 0, 0, 10, 0}, mysqlString("42"), mysqlString("43"), {254, 0, 0, 10, 0}, {0, 4, 0, 10, 0, 0, 0}, mysqlError(1644, "45000", "fixture late error")}
		for i, p := range packets {
			if mysqlWrite(c, byte(i+1), p) != nil {
				return true
			}
		}
		return true
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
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
	var result model.QueryResult
	e = conn.Raw(func(raw any) error {
		var e error
		result, _, e = nativeExecute(ctx, raw, "CALL fixture_multi()", 1, false, true, model.DefaultByteBudget())
		return e
	})
	if e != nil || result.RowsAffected == nil || *result.RowsAffected != 3 || len(result.MoreResults) != 3 {
		t.Fatal(result, e)
	}
	row, ack, failed := result.MoreResults[0], result.MoreResults[1], result.MoreResults[2]
	if len(row.Rows) != 1 || !row.Truncated || ack.RowsAffected == nil || *ack.RowsAffected != 4 || !failed.Errored || failed.Message == nil || *failed.Message != "error returned from database: 1644 (45000): fixture late error" {
		t.Fatal(result)
	}
}

func TestNativeExactMetadataRetainsBooleanBitAndFullCollation(t *testing.T) {
	f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
		if q != "SELECT exact_metadata" {
			return false
		}
		type field struct {
			name           string
			typ            byte
			flags, charset uint16
			length         uint32
		}
		fields := []field{{"boolean", 1, 32 | 128, 63, 1}, {"bits", 16, 32 | 128, 63, 16}, {"wide_charset", 253, 0, 319, 40}, {"binary_charset", 253, 0, 63, 40}}
		packets := [][]byte{{4}}
		for _, f := range fields {
			var col []byte
			for _, s := range []string{"def", "", "", "", f.name, ""} {
				col = append(col, mysqlString(s)...)
			}
			col = append(col, 12)
			col = binary.LittleEndian.AppendUint16(col, f.charset)
			col = binary.LittleEndian.AppendUint32(col, f.length)
			col = append(col, f.typ)
			col = binary.LittleEndian.AppendUint16(col, f.flags)
			col = append(col, 0, 0, 0)
			packets = append(packets, col)
		}
		row := mysqlString("1")
		row = append(row, 2, 1, 255)
		row = append(row, mysqlString("abc")...)
		row = append(row, mysqlString("abc")...)
		packets = append(packets, []byte{254, 0, 0, 2, 0}, row, []byte{254, 0, 0, 2, 0})
		for i, p := range packets {
			if mysqlWrite(c, byte(i+1), p) != nil {
				return true
			}
		}
		return true
	})
	cfg := fixtureConfig(f)
	p := newPoolManager()
	defer p.Close(context.Background(), cfg.CacheKey())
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
	var r model.QueryResult
	e = conn.Raw(func(raw any) error {
		var e error
		r, _, e = nativeExecute(ctx, raw, "SELECT exact_metadata", 10, false, false, model.DefaultByteBudget())
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	names := []string{"BOOLEAN", "BIT", "VARCHAR", "VARCHAR"}
	for i, name := range names {
		if r.Columns[i].TypeHint == nil || *r.Columns[i].TypeHint != name {
			t.Errorf("source metadata column%d hint=%v want%s", i, r.Columns[i].TypeHint, name)
		}
	}
	data, e := json.Marshal(r.Rows)
	if e != nil || string(data) != `[[1,511,"abc","YWJj"]]` {
		t.Fatal("source typed values lost exact field metadata", string(data), e)
	}
}
