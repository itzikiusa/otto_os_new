package agentrun

import "testing"

func TestSourceScreenKeepsPrintableTextOnly(t *testing.T) {
	for _, c := range []struct {
		raw  []byte
		want string
	}{{[]byte("one\n\r\ttwo\x00\x7f"), "one   two"}, {[]byte("\x1b[31mred\x1b[0m\x1b]0;title\x07!"), "red!"}, {[]byte{'o', 'k', 0xff}, "ok\ufffd"}} {
		if got := StripANSI(c.raw); got != c.want {
			t.Fatalf("%q != %q", got, c.want)
		}
	}
}
