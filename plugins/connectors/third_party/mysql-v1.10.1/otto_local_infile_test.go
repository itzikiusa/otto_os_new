// Otto's local-infile authority regression tests. No filesystem/global registry.
package mysql

import (
	"context"
	"database/sql/driver"
	"fmt"
	"io"
	"testing"
)

func TestOttoLocalInfileCapabilityIsOptIn(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		c := NewConfig()
		c.LocalInfile = enabled
		mc := &mysqlConn{cfg: c}
		mc.initCapabilities(^capabilityFlag(0), 0, c)
		if got := mc.capabilities&clientLocalFiles != 0; got != enabled {
			t.Fatal("LOCAL_FILES advertisement", enabled, got)
		}
	}
}
func TestOttoGrantOwnedExactAndOneShot(t *testing.T) {
	mc := &mysqlConn{cfg: &Config{LocalInfile: true}}
	original := []byte("private fixture")
	if e := mc.AuthorizeLocalInfile("exact.csv", original); e != nil {
		t.Fatal(e)
	}
	original[0] = 'X'
	mc.beginLocalInfileCommand(comQuery)
	data, e := mc.takeLocalInfile("exact.csv")
	if e != nil || string(data) != "private fixture" {
		t.Fatal("grant not privately owned", e)
	}
	if _, e = mc.takeLocalInfile("exact.csv"); e == nil {
		t.Fatal("replayed grant")
	}
	if e = mc.AuthorizeLocalInfile("exact.csv", []byte("next")); e != nil {
		t.Fatal(e)
	}
	mc.beginLocalInfileCommand(comQuery)
	if _, e = mc.takeLocalInfile("wrong.csv"); e == nil {
		t.Fatal("server-selected filename accepted")
	}
	if _, e = mc.takeLocalInfile("exact.csv"); e == nil {
		t.Fatal("mismatch did not consume grant")
	}
	other := &mysqlConn{cfg: &Config{LocalInfile: true}}
	if _, e = other.takeLocalInfile("exact.csv"); e == nil {
		t.Fatal("cross-connection authorization")
	}
}
func TestOttoGrantClearedByNextCommandAndExplicitRetirement(t *testing.T) {
	mc := &mysqlConn{cfg: &Config{LocalInfile: true}}
	for _, cmd := range []byte{comPing, comQuery} {
		if e := mc.AuthorizeLocalInfile("x", []byte("fixture")); e != nil {
			t.Fatal(e)
		}
		mc.beginLocalInfileCommand(comQuery)
		mc.beginLocalInfileCommand(cmd)
		if _, e := mc.takeLocalInfile("x"); e == nil {
			t.Fatal("unused grant survives command", cmd)
		}
	}
	if e := mc.AuthorizeLocalInfile("x", []byte("fixture")); e != nil {
		t.Fatal(e)
	}
	mc.ClearLocalInfile()
	mc.beginLocalInfileCommand(comQuery)
	if _, e := mc.takeLocalInfile("x"); e == nil {
		t.Fatal("retired grant survives")
	}
	mc.status = statusNoBackslashEscapes
	if !mc.NoBackslashEscapes() {
		t.Fatal("server mode ignored")
	}
	disabled := &mysqlConn{cfg: NewConfig()}
	if e := disabled.AuthorizeLocalInfile("x", []byte("fixture")); e == nil {
		t.Fatal("disabled shared connection granted files")
	}
}

func TestOttoEarlyExecutionErrorsConsumePendingGrant(t *testing.T) {
	cases := []struct {
		name string
		run  func(*mysqlConn) error
	}{
		{"already-canceled-query", func(mc *mysqlConn) error {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, e := mc.QueryContext(ctx, "LOAD", nil)
			return e
		}},
		{"already-canceled-exec", func(mc *mysqlConn) error {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, e := mc.ExecContext(ctx, "LOAD", nil)
			return e
		}},
		{"exec-unsupported-argument", func(mc *mysqlConn) error { _, e := mc.Exec("LOAD ?", []driver.Value{int64(1)}); return e }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mc := &mysqlConn{cfg: &Config{LocalInfile: true}}
			if e := mc.AuthorizeLocalInfile("x", []byte("fixture")); e != nil {
				t.Fatal(e)
			}
			if e := tc.run(mc); e == nil {
				t.Fatal("fixture must fail before execution")
			}
			mc.beginLocalInfileCommand(comQuery)
			if _, e := mc.takeLocalInfile("x"); e == nil {
				t.Fatal("failed command left pending host-file authority")
			}
		})
	}
}

func TestOttoTerminalNativeRowsEraseUnusedAuthority(t *testing.T) {
	for _, binaryMode := range []bool{false, true} {
		for _, failure := range []bool{false, true} {
			t.Run(fmt.Sprint(binaryMode, failure), func(t *testing.T) {
				mc := &mysqlConn{cfg: &Config{LocalInfile: true}, maxAllowedPacket: 1024, buf: newBuffer()}
				if e := mc.AuthorizeLocalInfile("x", []byte("fixture")); e != nil {
					t.Fatal(e)
				}
				mc.beginLocalInfileCommand(comQuery)
				owned := mc.localInfile.active.data
				payload := []byte{254, 0, 0, 2, 0}
				if failure {
					payload = []byte{255, 1, 0, '#', 'H', 'Y', '0', '0', '0', 'b', 'a', 'd'}
				}
				mc.buf.buf = append([]byte{byte(len(payload)), 0, 0, 0}, payload...)
				base := mysqlRows{mc: mc}
				var e error
				if binaryMode {
					r := &binaryRows{mysqlRows: base}
					e = r.Next(nil)
				} else {
					r := &textRows{mysqlRows: base}
					e = r.Next(nil)
				}
				if failure && e == nil || !failure && e != io.EOF {
					t.Fatal("fixture terminal response", e)
				}
				if mc.localInfile.active != nil {
					t.Fatal("terminal native row response retained unused host-file authority")
				}
				for _, b := range owned {
					if b != 0 {
						t.Fatal("owned host-file bytes were not erased")
					}
				}
			})
		}
	}
}
