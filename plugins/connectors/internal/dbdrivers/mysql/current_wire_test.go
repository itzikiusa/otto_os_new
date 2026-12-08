package mysql

import (
	"testing"

	native "github.com/go-sql-driver/mysql"
)

func TestCurrentWireMarksOnlyBinaryCollatedVariableBytes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		column native.NativeColumnMetadata
		raw    []byte
		want   string
		binary bool
	}{
		{"show text", native.NativeColumnMetadata{Type: 253, Flags: 128, Charset: 45}, []byte("hello"), "hello", false},
		{"binary bytes", native.NativeColumnMetadata{Type: 253, Flags: 128, Charset: 63}, []byte("hello"), "aGVsbG8=", true},
		{"geometry", native.NativeColumnMetadata{Type: 255, Charset: 63}, []byte("hello"), "aGVsbG8=", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typ, err := sourceColumnType(tc.column)
			if err != nil {
				t.Fatal(err)
			}
			col := resultColumn("example", typ, tc.column)
			if got := decodeNativeCell(typ, tc.raw, tc.column); got != tc.want || col.Binary != tc.binary {
				t.Errorf("got data %#v binary=%t, want %q binary=%t", got, col.Binary, tc.want, tc.binary)
			}
		})
	}
}
