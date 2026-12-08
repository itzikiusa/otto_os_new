package sourceform

import "testing"

func TestSourceFormComponentPreservesMalformedEscapesAndLossyUTF8(t *testing.T) {
	for _, tc := range [][2]string{{"a+b%2Bc", "a b+c"}, {"%61%GG%62", "a%GGb"}, {"%+1", "% 1"}, {"%", "%"}, {"%1", "%1"}, {"%FF%FE%E2%82", "���"}, {"%F0%90%80", "�"}, {"%E0%80%80", "���"}, {"%2f%3d%26", "/=&"}, {"%00", "\x00"}, {"%252B", "%2B"}} {
		if got := DecodeComponent(tc[0]); got != tc[1] {
			t.Fatalf("%q got%q want%q", tc[0], got, tc[1])
		}
	}
}
