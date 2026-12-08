package browserlive

import (
	"encoding/base64"
	"fmt"
)

var liveBase64Table = func() [256]byte {
	var table [256]byte
	for i := range table {
		table[i] = 255
	}
	for i, c := range []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/") {
		table[c] = byte(i)
	}
	return table
}()

// Chromium payloads use Rust base64 STANDARD: canonical padding and zero spare
// bits, with CR/LF rejected. Go's standard decoder alone ignores CR/LF and its
// non-strict form accepts discarded nonzero bits. Preserve the source error
// projection as well as its accepted language.
func decodeLiveBase64(input string) ([]byte, error) {
	invalid := func(index int, b byte) error { return fmt.Errorf("Invalid symbol %d, offset %d.", b, index) }
	remainder := len(input) % 4
	if remainder == 1 {
		last := input[len(input)-1]
		if last != '=' && liveBase64Table[last] == 255 {
			return nil, invalid(len(input)-1, last)
		}
	}
	nonterminal := len(input) - remainder
	if remainder == 0 {
		nonterminal = max(0, nonterminal-4)
	}
	for i := 0; i < nonterminal; i++ {
		if liveBase64Table[input[i]] == 255 {
			return nil, invalid(i, input[i])
		}
	}
	morsels, padding, firstPadding := 0, 0, 0
	var values [4]byte
	var last byte
	for i := nonterminal; i < len(input); i++ {
		b := input[i]
		offset := i - nonterminal
		if b == '=' {
			if offset < 2 {
				return nil, invalid(i, b)
			}
			if padding == 0 {
				firstPadding = offset
			}
			padding++
			continue
		}
		if padding > 0 {
			return nil, invalid(nonterminal+firstPadding, '=')
		}
		last = b
		value := liveBase64Table[b]
		if value == 255 {
			return nil, invalid(i, b)
		}
		values[morsels] = value
		morsels++
	}
	if len(input) > 0 && morsels < 2 {
		return nil, fmt.Errorf("Invalid input length: %d", nonterminal+morsels)
	}
	if (padding+morsels)%4 != 0 {
		return nil, fmt.Errorf("Invalid padding")
	}
	if morsels == 2 && values[1]&15 != 0 || morsels == 3 && values[2]&3 != 0 {
		return nil, fmt.Errorf("Invalid last symbol %d, offset %d.", last, nonterminal+morsels-1)
	}
	return base64.StdEncoding.Strict().DecodeString(input)
}
