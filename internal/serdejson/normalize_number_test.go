package serdejson

import "testing"

func TestNormalizeNumberRetainsSerdeKindsAndCanonicalFloat(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{{"0", "0"}, {"-0", "-0.0"}, {"1.0", "1.0"}, {"1e3", "1000.0"}, {"9223372036854775808", "9223372036854775808"}, {"18446744073709551615", "18446744073709551615"}, {"18446744073709551616", "1.8446744073709552e+19"}, {"-9223372036854775809", "-9.223372036854776e+18"}} {
		got, err := NormalizeNumber(tt.raw)
		if err != nil || string(got) != tt.want {
			t.Fatalf("%s => %s %v want %s", tt.raw, got, err, tt.want)
		}
	}
	for _, raw := range []string{"+1", "01", "1 2", "true", "NaN", "1e400", "", "1\x00"} {
		if _, err := NormalizeNumber(raw); err == nil {
			t.Fatalf("invalid number accepted %q", raw)
		}
	}
}
