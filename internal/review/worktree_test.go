package review

import (
	"testing"
)

func TestSourceSHAFullAndAbbreviatedHeadsOnly(t *testing.T) {
	full := "0123456789abcdef0123456789abcdef01234567"
	for _, h := range []string{full, full[:12], full[:7], "  " + full[:12] + "  ", "0123456789ABCDEF0123456789ABCDEF01234567"} {
		if !SHAMatches(full, h) {
			t.Fatal(h)
		}
	}
	for _, h := range []string{"", full[:6], full + "0", "1123456789ab"} {
		if SHAMatches(full, h) {
			t.Fatal(h)
		}
	}
}
