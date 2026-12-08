// Package sourcebase64 preserves pinned Rust base64 STANDARD decoding and errors.
package sourcebase64

import (
	"encoding/base64"
	"fmt"
)

func morsel(c byte) int {
	switch {
	case c >= 'A' && c <= 'Z':
		return int(c - 'A')
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 26
	case c >= '0' && c <= '9':
		return int(c-'0') + 52
	case c == '+':
		return 62
	case c == '/':
		return 63
	}
	return -1
}
func invalidSymbol(index int, c byte) error {
	return fmt.Errorf("Invalid symbol %d, offset %d.", c, index)
}

// DecodeStandard follows pinned base640.22.1's GeneralPurpose STANDARD
// preflight/nonterminal/suffix validation order and exact diagnostics. Only
// validated canonical input reaches the standard-library byte decoder.
func DecodeStandard(input string) ([]byte, error) {
	n := len(input)
	rem := n % 4
	if rem == 1 && input[n-1] != '=' && morsel(input[n-1]) < 0 {
		return nil, invalidSymbol(n-1, input[n-1])
	}
	start := n - rem
	if rem == 0 {
		start = max(0, start-4)
	}
	for i := 0; i < start; i++ {
		if morsel(input[i]) < 0 {
			return nil, invalidSymbol(i, input[i])
		}
	}
	count, pads, firstPad := 0, 0, 0
	var m [4]int
	var last byte
	for off := 0; start+off < n; off++ {
		b := input[start+off]
		if b == '=' {
			if off < 2 {
				return nil, invalidSymbol(start+off, b)
			}
			if pads == 0 {
				firstPad = off
			}
			pads++
			continue
		}
		if pads > 0 {
			return nil, invalidSymbol(start+firstPad, '=')
		}
		last = b
		v := morsel(b)
		if v < 0 {
			return nil, invalidSymbol(start+off, b)
		}
		m[count] = v
		count++
	}
	if n > 0 && count < 2 {
		return nil, fmt.Errorf("Invalid input length: %d", start+count)
	}
	if (pads+count)%4 != 0 {
		return nil, fmt.Errorf("Invalid padding")
	}
	if count == 2 && m[1]&15 != 0 || count == 3 && m[2]&3 != 0 {
		return nil, fmt.Errorf("Invalid last symbol %d, offset %d.", last, start+count-1)
	}
	return base64.StdEncoding.Strict().DecodeString(input)
}
