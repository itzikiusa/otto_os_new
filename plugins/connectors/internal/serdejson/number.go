package serdejson

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

type numberKind uint8

const (
	unsignedNumber numberKind = iota
	signedNumber
	floatNumber
)

type parserNumber struct {
	kind     numberKind
	unsigned uint64
	signed   int64
	floating float64
}

var errNumberRange = errors.New("number out of range")

// parseNumber follows serde_json151's default (non-float_roundtrip) ParserNumber
// selection. Integers remain u64/i64 while representable; -0, negative i64
// underflow, or u64 overflow become f64. Overflowing significands retain the
// largest u64 prefix and account for discarded integer digits in the exponent.
// This is deliberately not strconv.ParseFloat over the original lexeme: that
// would change Serde's truncated-significand arithmetic and its diagnostics.
func parseNumber(raw string) (parserNumber, error) {
	positive := !strings.HasPrefix(raw, "-")
	digits := raw
	if !positive {
		digits = digits[1:]
	}
	mantissa, explicit := digits, ""
	if i := strings.IndexAny(digits, "eE"); i >= 0 {
		mantissa, explicit = digits[:i], digits[i+1:]
	}
	integer, fraction := mantissa, ""
	decimal := false
	if i := strings.IndexByte(mantissa, '.'); i >= 0 {
		integer, fraction, decimal = mantissa[:i], mantissa[i+1:], true
	}
	var significand uint64
	overflow := false
	exponent := 0
	maxUint := ^uint64(0)
	appendDigit := func(d byte) bool {
		n := uint64(d - '0')
		if significand > maxUint/10 || significand == maxUint/10 && n > maxUint%10 {
			return false
		}
		significand = significand*10 + n
		return true
	}
	for _, d := range []byte(integer) {
		if overflow || !appendDigit(d) {
			overflow = true
			exponent++
		}
	}
	if !overflow && !decimal && explicit == "" {
		if positive {
			return parserNumber{kind: unsignedNumber, unsigned: significand}, nil
		}
		negative := -int64(significand)
		if negative < 0 {
			return parserNumber{kind: signedNumber, signed: negative}, nil
		}
		// Includes negative zero; sign survives the floating-point conversion.
		return parserNumber{kind: floatNumber, floating: -float64(significand)}, nil
	}
	for _, d := range []byte(fraction) {
		if !appendDigit(d) {
			break
		}
		exponent--
	}
	if explicit != "" {
		e, err := strconv.ParseInt(explicit, 10, 32)
		if err != nil {
			if strings.HasPrefix(explicit, "-") {
				return parserNumber{kind: floatNumber, floating: math.Copysign(0, sign(positive))}, nil
			}
			if significand == 0 {
				return parserNumber{kind: floatNumber, floating: math.Copysign(0, sign(positive))}, nil
			}
			return parserNumber{}, errNumberRange
		}
		// Bodies are finite-length; clamp only after combining with the digit shift.
		exponent += int(e)
	}
	f := float64(significand)
	for {
		if exponent >= -308 && exponent <= 308 {
			pow, _ := strconv.ParseFloat("1e"+strconv.Itoa(abs(exponent)), 64)
			if exponent >= 0 {
				f *= pow
			} else {
				f /= pow
			}
			break
		}
		if f == 0 {
			break
		}
		if exponent >= 0 {
			return parserNumber{}, errNumberRange
		}
		f /= 1e308
		exponent += 308
	}
	if math.IsInf(f, 0) {
		return parserNumber{}, errNumberRange
	}
	if !positive {
		f = -f
	}
	return parserNumber{kind: floatNumber, floating: f}, nil
}
func sign(positive bool) float64 {
	if positive {
		return 1
	}
	return -1
}
func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
func (n parserNumber) unexpected() string {
	switch n.kind {
	case unsignedNumber:
		return "integer `" + strconv.FormatUint(n.unsigned, 10) + "`"
	case signedNumber:
		return "integer `" + strconv.FormatInt(n.signed, 10) + "`"
	default:
		return "floating point `" + formatFloat(n.floating) + "`"
	}
}

// serde_json's JsonUnexpected delegates to zmij1.0.23, whose f64 fixed-decimal
// range is -5..=15. Keep a decimal point for integral fixed-form floats; use an
// explicit exponent sign without zero padding in scientific form.
func formatFloat(f float64) string {
	scientific := strconv.FormatFloat(f, 'e', -1, 64)
	i := strings.IndexByte(scientific, 'e')
	exponent, _ := strconv.Atoi(scientific[i+1:])
	if exponent >= -5 && exponent <= 15 {
		fixed := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.ContainsRune(fixed, '.') {
			fixed += ".0"
		}
		return fixed
	}
	exp := strconv.Itoa(exponent)
	if exponent >= 0 {
		exp = "+" + exp
	}
	return scientific[:i] + "e" + exp
}
