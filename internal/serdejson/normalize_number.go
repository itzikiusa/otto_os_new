package serdejson

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// NormalizeNumber materializes and renders one JSON number using the same
// serde_json151 ParserNumber selection/float formatter as the shared decoder.
// In particular this retains unsigned integers, negative zero and the source's
// truncated-significand overflow arithmetic rather than reparsing with Go f64.
func NormalizeNumber(raw string) (json.Number, error) {
	p := &parser{b: []byte(raw)}
	c := p.peek()
	if c != '-' && (c < '0' || c > '9') {
		return "", errors.New("expected a JSON number")
	}
	if err := p.number("", false); err != nil {
		return "", err
	}
	if p.peek() != 0 || p.i != len(p.b) {
		return "", errors.New("trailing characters after JSON number")
	}
	number, err := parseNumber(strings.Trim(raw, " \r\n\t"))
	if err != nil {
		return "", err
	}
	switch number.kind {
	case unsignedNumber:
		return json.Number(strconv.FormatUint(number.unsigned, 10)), nil
	case signedNumber:
		return json.Number(strconv.FormatInt(number.signed, 10)), nil
	default:
		return json.Number(formatFloat(number.floating)), nil
	}
}
