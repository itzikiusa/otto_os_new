package native

import (
	"bytes"
	"testing"
)

func TestSourceCanonicalBase64Diagnostics(t *testing.T) {
	// Preserve the existing transcript HTTP source cases verbatim. The leaf
	// deliberately does not trim; source callers own their surrounding trim.
	for _, tt := range []struct{ input, want string }{
		{"!AAA!", "Invalid symbol 33, offset 4."},
		{"AAA=AAAA", "Invalid symbol 61, offset 3."},
		{"AA=A", "Invalid symbol 61, offset 2."},
		{"AAAAA", "Invalid input length: 5"},
		{"AA", "Invalid padding"},
		{"AB==", "Invalid last symbol 66, offset 1."},
		{"AAB=", "Invalid last symbol 66, offset 2."},
		{"A===", "Invalid symbol 61, offset 1."},
		{"AAA!", "Invalid symbol 33, offset 3."},
		{"AA\n=", "Invalid symbol 10, offset 2."},
	} {
		raw, err := decodeStandardBase64(tt.input)
		if err == nil || err.Error() != tt.want || raw != nil {
			t.Fatalf("%q got %v, %v; want nil, %s", tt.input, raw, err, tt.want)
		}
	}
}

func TestCanonicalStandardBytesAndNoImplicitTrimming(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  []byte
	}{
		{"", []byte{}},
		{"AA==", []byte{0}},
		{"AAA=", []byte{0, 0}},
		{"AAAA", []byte{0, 0, 0}},
		{"/+7d", []byte{0xff, 0xee, 0xdd}},
		{"aGVsbG8=", []byte("hello")},
	} {
		got, err := decodeStandardBase64(tt.input)
		if err != nil || !bytes.Equal(got, tt.want) {
			t.Fatalf("%q got %v, %v; want %v", tt.input, got, err, tt.want)
		}
	}
	if _, err := decodeStandardBase64(" aA=="); err == nil {
		t.Fatal("leaf silently trimmed source caller input")
	}
}
