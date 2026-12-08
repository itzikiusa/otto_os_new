package rustutf8

import "testing"

func TestRustSequenceGrouping(t *testing.T) {
	for _, tt := range []struct {
		raw  []byte
		want string
	}{
		{[]byte{0xff, 0xfe, 0xe2, 0x82}, "���"},
		{[]byte{0xf0, 0x90, 0x80}, "�"},
		{[]byte{0xe0, 0x80, 0x80}, "���"},
		{[]byte{0xed, 0xa0, 0x80}, "���"},
		{[]byte{0xe2, 0x82, 'x'}, "�x"},
		{[]byte("valid λ😀�"), "valid λ😀�"},
	} {
		if got := Lossy(tt.raw); got != tt.want {
			t.Fatalf("%x => %q want %q", tt.raw, got, tt.want)
		}
	}
}
