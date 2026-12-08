package mysql

import (
	"database/sql/driver"
	"io"
	"reflect"
	"testing"
)

func TestOttoNativeColumnMetadataBoundsAndValueCopy(t *testing.T) {
	rows := &textRows{mysqlRows: mysqlRows{rs: resultSet{columns: []mysqlField{{fieldType: fieldTypeTiny, flags: flagUnsigned | flagBinary, length: 1, charSet: 63}}}}}
	for _, index := range []int{-1, 1, 100} {
		if _, ok := rows.NativeColumnMetadata(index); ok {
			t.Fatal("out-of-range metadata accepted", index)
		}
	}
	value, ok := rows.NativeColumnMetadata(0)
	if !ok || value.Type != 1 || value.Flags != 32|128 || value.Length != 1 || value.Charset != 63 {
		t.Fatal(value, ok)
	}
	value.Type = 255
	again, _ := rows.NativeColumnMetadata(0)
	if again.Type != 1 {
		t.Fatal("metadata aliases native state")
	}
}

func TestOttoOriginalValueLengthsAreCopiedBeforeNativeConversion(t *testing.T) {
	mc := &mysqlConn{cfg: NewConfig(), maxAllowedPacket: 1024, buf: newBuffer()}
	payload := []byte{4, '2', '0', '2', '6', 6, '0', '0', '0', '0', '0', '1', 251}
	mc.buf.buf = append([]byte{byte(len(payload)), 0, 0, 0}, payload...)
	mc.buf.buf = append(mc.buf.buf, 5, 0, 0, 1, 254, 0, 0, 2, 0)
	rows := &textRows{mysqlRows: mysqlRows{mc: mc, rs: resultSet{columns: []mysqlField{{fieldType: fieldTypeYear}, {fieldType: fieldTypeLong}, {fieldType: fieldTypeVarString}}}}}
	if got := rows.NativeValueLengths(); got != nil {
		t.Fatal("exposed stale lengths before row", got)
	}
	dest := make([]driver.Value, 3)
	if e := rows.Next(dest); e != nil {
		t.Fatal(e)
	}
	got := rows.NativeValueLengths()
	if !reflect.DeepEqual(got, []int{4, 6, -1}) {
		t.Fatal(got)
	}
	if dest[0] != int64(2026) || dest[1] != int64(1) || dest[2] != nil {
		t.Fatal("changed upstream values", dest)
	}
	got[0] = 999
	if next := rows.NativeValueLengths(); next[0] != 4 {
		t.Fatal("lengths alias mutable native state", next)
	}
	if e := rows.Next(dest); e != io.EOF {
		t.Fatal(e)
	}
	if got := rows.NativeValueLengths(); got != nil {
		t.Fatal("terminal Next retained lengths", got)
	}

}
