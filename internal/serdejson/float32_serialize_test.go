package serdejson

import (
	"math"
	"strconv"
	"testing"
)

// Primary source: serde_json1.0.151 ser.rs write_f32 -> zmij1.0.23
// FloatTraits<f32> fixed exponent -6..=12. These are not f64 Value casts.
func TestSourceFloat32FormattingVectors(t *testing.T) {
	for _, v := range []struct {
		f float32
		s string
	}{{0, "0.0"}, {float32(math.Copysign(0, -1)), "-0.0"}, {.1, "0.1"}, {4.2, "4.2"}, {1e-6, "0.000001"}, {1e-7, "1e-7"}, {1e12, "1000000000000.0"}, {1e13, "1e+13"}, {16777217, "16777216.0"}, {math.MaxFloat32, "3.4028235e+38"}, {math.SmallestNonzeroFloat32, "1e-45"}, {float32(math.Inf(1)), "null"}, {float32(math.Inf(-1)), "null"}, {float32(math.NaN()), "null"}} {
		if got := string(MarshalFloat32(v.f)); got != v.s {
			t.Fatalf("bits=%08x got %s want %s", math.Float32bits(v.f), got, v.s)
		}
	}
}
func TestSourceFloat32ExponentSignAndSubnormalRoundtrip(t *testing.T) {
	n := 0
	for exp := uint32(0); exp < 255; exp++ {
		for _, mant := range []uint32{0, 1, 2, 3, 0x3fffff, 0x400000, 0x7ffffe, 0x7fffff} {
			for _, sign := range []uint32{0, 0x80000000} {
				bits := sign | exp<<23 | mant
				f := math.Float32frombits(bits)
				s := string(MarshalFloat32(f))
				parsed, e := strconv.ParseFloat(s, 32)
				if e != nil || math.Float32bits(float32(parsed)) != bits {
					t.Fatalf("%08x %s %v", bits, s, e)
				}
				n++
			}
		}
	}
	if n != 4080 {
		t.Fatal(n)
	}
}
