package postgres

import (
	"encoding/binary"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestCurrentNumericAndBitWireRendering(t *testing.T) {
	numeric := func(words ...uint16) []byte {
		var b []byte
		for _, word := range words {
			b = binary.BigEndian.AppendUint16(b, word)
		}
		return b
	}
	for _, tc := range []struct {
		oid  uint32
		raw  []byte
		want string
	}{
		{pgtype.NumericOID, numeric(2, 0, 0, 2, 1, 1000), "1.10"},
		{pgtype.NumericOID, numeric(1, 0xffff, 0, 6, 5), "0.000500"},
		{pgtype.NumericOID, numeric(0, 0, 0, 3), "0.000"},
		{pgtype.NumericOID, numeric(0, 0, 0xc000, 0), "NaN"},
		{pgtype.NumericOID, numeric(0, 0, 0xd000, 0), "Infinity"},
		{pgtype.NumericOID, numeric(0, 0, 0xf000, 0), "-Infinity"},
		{pgtype.BitOID, []byte{0, 0, 0, 5, 0b1010_1000}, "10101"},
		{pgtype.VarbitOID, []byte{0, 0, 0, 6, 0b0011_0100}, "001101"},
	} {
		got, err := decodeCell(pgtype.NewMap(), tc.oid, pgtype.BinaryFormatCode, tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("oid %d raw %x got %#v (%v), want %q", tc.oid, tc.raw, got, err, tc.want)
		}
	}
}
