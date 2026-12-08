package chronotime

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
)

func TestStrictLegacyDenseCompatibilitySnapshot(t *testing.T) {
	base := "2026-01-01T12:34:56.123456789Z"
	inputs := []string{}
	for n := 0; n <= len(base); n++ {
		inputs = append(inputs, base[:n])
	}
	for i := range len(base) {
		for c := 0; c < 128; c++ {
			b := []byte(base)
			b[i] = byte(c)
			inputs = append(inputs, string(b))
		}
	}
	for _, head := range []string{"0000-01-01", "2026-00-32", "2026-02-30", "2026-01-01", "9999-12-31"} {
		for _, clock := range []string{"00:00:00", "24:00:00", "00:60:00", "00:00:60", "00:00:61", "xx:00:00"} {
			for _, tail := range []string{"", "Z", "z", "Zx", "Z ", ".Z", ".", ".1Z", "+00:00", "+99:00", "+99:00x", "+00:99", "−23:59", "UTC", "+0000"} {
				inputs = append(inputs, head+"T"+clock+tail)
			}
		}
	}
	hash := sha256.New()
	for _, input := range inputs {
		value, e := ParseRFC3339(input)
		result := "syntax"
		if e == nil {
			result = value.RFC3339()
		} else if e == ErrRange {
			result = "range"
		} else if e != ErrSyntax {
			t.Fatal("coarse error type changed", e)
		}
		hash.Write([]byte(strconv.Quote(input) + ":" + result + "\n"))
	}
	got := hex.EncodeToString(hash.Sum(nil))
	t.Log("legacy compatibility inputs", len(inputs), "sha256", got)
	// Captured from the untouched legacy parser before detailed-mode refactoring.
	const want = "1d545da85adc43c3a11a4e24193cc7fdc59e9c2a432334222c1ae211982a9393"
	if got != want {
		t.Fatal("strict legacy behavior changed", got, want)
	}
}
