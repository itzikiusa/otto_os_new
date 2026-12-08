package chronotime

import (
	"strconv"
	"strings"
	"time"
	"unicode"
)

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, b := range []byte(s) {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}
func number(s string) int { n, _ := strconv.Atoi(s); return n }
func fractionNanos(s string) (uint32, error) {
	return fractionNanosMode(s, false)
}
func fractionNanosMode(s string, detailed bool) (uint32, error) {
	if !digits(s) {
		kind := ParseInvalid
		if s == "" {
			kind = ParseTooShort
		}
		return 0, parseFailure(detailed, kind, ErrSyntax)
	}
	if len(s) > 9 {
		s = s[:9]
	}
	for len(s) < 9 {
		s += "0"
	}
	n, e := strconv.ParseUint(s, 10, 32)
	return uint32(n), e
}

// build checks local calendar fields before converting the fixed minute offset
// to UTC, preserving an extra leap fraction rather than normalizing it.
func build(year, month, day, hour, minute, second int, fraction uint32, offset int) (Time, error) {
	if year < MinYear || year > MaxYear || month < 1 || month > 12 || day < 1 || day > 31 || hour < 0 || hour > 23 || minute < 0 || minute > 59 || second < 0 || second > 60 {
		return Time{}, ErrRange
	}
	leap := second == 60
	if leap {
		second = 59
	}
	base := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC)
	if base.Year() != year || int(base.Month()) != month || base.Day() != day {
		return Time{}, ErrRange
	}
	if leap {
		fraction += nanosPerSecond
	}
	return FromUnix(base.Unix()-int64(offset), fraction)
}
func parseOffset(s string, relaxed bool) (int, error) {
	return parseOffsetMode(s, relaxed, false)
}
func parseOffsetMode(s string, relaxed, detailed bool) (int, error) {
	fail := func(kind ParseErrorKind, legacy error) (int, error) { return 0, parseFailure(detailed, kind, legacy) }
	if detailed {
		consumed := 0
		if len(s) > 0 && (s[0] == 'Z' || s[0] == 'z') {
			consumed = 1
		} else if relaxed && len(s) >= 3 && strings.EqualFold(s[:3], "UTC") {
			consumed = 3
		}
		if consumed != 0 {
			if s[consumed:] != "" && (!relaxed || strings.TrimSpace(s[consumed:]) != "") {
				return fail(ParseTooLong, ErrSyntax)
			}
			return 0, nil
		}
	}
	if s == "Z" || s == "z" || relaxed && strings.EqualFold(s, "UTC") {
		return 0, nil
	}
	if strings.HasPrefix(s, "−") {
		s = "-" + strings.TrimPrefix(s, "−")
	}
	if len(s) < 1 || (s[0] != '+' && s[0] != '-') {
		kind := ParseInvalid
		if len(s) == 0 {
			kind = ParseTooShort
		}
		return fail(kind, ErrSyntax)
	}
	negative := s[0] == '-'
	s = s[1:]
	if len(s) < 2 || !digits(s[:2]) {
		kind := ParseInvalid
		if len(s) < 2 {
			kind = ParseTooShort
		}
		return fail(kind, ErrSyntax)
	}
	hour := number(s[:2])
	s = s[2:]
	if relaxed {
		s = strings.TrimLeftFunc(s, func(c rune) bool { return c == ':' || unicode.IsSpace(c) })
	} else {
		if len(s) == 0 || s[0] != ':' {
			kind := ParseInvalid
			if len(s) == 0 {
				kind = ParseTooShort
			}
			return fail(kind, ErrSyntax)
		}
		s = s[1:]
	}
	if detailed {
		if len(s) < 2 {
			return fail(ParseTooShort, ErrSyntax)
		}
		if !digits(s[:2]) {
			return fail(ParseInvalid, ErrSyntax)
		}
		if number(s[:2]) > 59 {
			return fail(ParseOutOfRange, ErrRange)
		}
		if s[2:] != "" && (!relaxed || strings.TrimSpace(s[2:]) != "") {
			return fail(ParseTooLong, ErrSyntax)
		}
		s = s[:2]
	} else if len(s) != 2 || !digits(s) {
		return fail(ParseInvalid, ErrSyntax)
	}
	minute := number(s)
	if hour > 23 || minute > 59 {
		return fail(ParseOutOfRange, ErrRange)
	}
	offset := (hour*60 + minute) * 60
	if negative {
		offset = -offset
	}
	return offset, nil
}

// ParseRFC3339 follows DateTime::parse_from_rfc3339, used by token SQL reads.
// The original coarse failure stages and sentinels remain unchanged.
func ParseRFC3339(s string) (Time, error) { return parseRFC3339Mode(s, false) }

// ParseRFC3339Detailed uses the same strict scanner and produces Chrono's exact
// first-failure diagnostic, unlike the relaxed Serde/FromStr parser. It retains
// typed ParseError with ErrSyntax/ErrRange unwrapping; it adds no accepted forms.
func ParseRFC3339Detailed(s string) (Time, error) { return parseRFC3339Mode(s, true) }

func parseRFC3339Mode(s string, detailed bool) (Time, error) {
	fail := func(kind ParseErrorKind, legacy error) (Time, error) {
		return Time{}, parseFailure(detailed, kind, legacy)
	}
	minimum := 20
	if detailed {
		minimum = 19
	}
	if len(s) < minimum {
		return fail(ParseTooShort, ErrSyntax)
	}
	if !detailed {
		// Historical API checked all digit slots and separators before constructing
		// the date. Keep this observable ErrSyntax-vs-ErrRange precedence intact.
		for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
			if s[i] < '0' || s[i] > '9' {
				return Time{}, ErrSyntax
			}
		}
		if s[4] != '-' || s[7] != '-' || s[13] != ':' || s[16] != ':' || (s[10] != 'T' && s[10] != 't' && s[10] != ' ') {
			return Time{}, ErrSyntax
		}
	}
	read := func(start, end int) (int, error) {
		if !digits(s[start:end]) {
			return 0, parseFailure(detailed, ParseInvalid, ErrSyntax)
		}
		return number(s[start:end]), nil
	}
	literal := func(at int, c byte) error {
		if s[at] != c {
			return parseFailure(detailed, ParseInvalid, ErrSyntax)
		}
		return nil
	}
	year, e := read(0, 4)
	if e != nil {
		return Time{}, e
	}
	if e = literal(4, '-'); e != nil {
		return Time{}, e
	}
	month, e := read(5, 7)
	if e != nil {
		return Time{}, e
	}
	if e = literal(7, '-'); e != nil {
		return Time{}, e
	}
	day, e := read(8, 10)
	if e != nil {
		return Time{}, e
	}
	if detailed {
		if _, e = build(year, month, day, 0, 0, 0, 0, 0); e != nil {
			return fail(ParseOutOfRange, e)
		}
	}
	if s[10] != 'T' && s[10] != 't' && s[10] != ' ' {
		return fail(ParseInvalid, ErrSyntax)
	}
	hour, e := read(11, 13)
	if e != nil {
		return Time{}, e
	}
	if e = literal(13, ':'); e != nil {
		return Time{}, e
	}
	minute, e := read(14, 16)
	if e != nil {
		return Time{}, e
	}
	if e = literal(16, ':'); e != nil {
		return Time{}, e
	}
	second, e := read(17, 19)
	if e != nil {
		return Time{}, e
	}
	end := 19
	var frac uint32
	if end < len(s) && s[end] == '.' {
		end++
		start := end
		for end < len(s) && s[end] >= '0' && s[end] <= '9' {
			end++
		}
		// scan::number distinguishes exhausted fraction input from a non-digit.
		if detailed && start == end && end < len(s) {
			return fail(ParseInvalid, ErrSyntax)
		}
		frac, e = fractionNanosMode(s[start:end], detailed)
		if e != nil {
			return Time{}, e
		}
	}
	// Source validates date before time scanning, then time AFTER fractional
	// scanning but BEFORE offset/trailing checks. Coarse mode defers construction.
	if detailed {
		if _, e = build(year, month, day, hour, minute, second, frac, 0); e != nil {
			return fail(ParseOutOfRange, e)
		}
	}
	offset, e := parseOffsetMode(s[end:], false, detailed)
	if e != nil {
		return Time{}, e
	}
	value, e := build(year, month, day, hour, minute, second, frac, offset)
	if e != nil {
		return fail(ParseOutOfRange, e)
	}
	return value, nil
}

// parseRelaxed follows the FromStr parser used by chrono's serde visitor:
// signed extended years, optional zero padding, component whitespace, UTC and
// offsets without a colon. SQL token timestamps deliberately use the strict API.
func parseRelaxed(s string) (Time, error) {
	return parseRelaxedMode(s, false)
}
func parseRelaxedMode(s string, detailed bool) (Time, error) {
	read := func(width int, signed bool, min, max int) (int, error) {
		s = strings.TrimLeftFunc(s, unicode.IsSpace)
		sign := ""
		if signed && len(s) > 0 && (s[0] == '+' || s[0] == '-') {
			sign = s[:1]
			s = s[1:]
			width = len(s)
		}
		end := 0
		for end < len(s) && end < width && s[end] >= '0' && s[end] <= '9' {
			end++
		}
		if end == 0 {
			kind := ParseInvalid
			if len(s) == 0 {
				kind = ParseTooShort
			}
			return 0, parseFailure(detailed, kind, ErrSyntax)
		}
		text := sign + s[:end]
		s = s[end:]
		v, e := strconv.ParseInt(text, 10, 32)
		if e != nil {
			return 0, parseFailure(detailed, ParseOutOfRange, ErrRange)
		}
		// Source Parsed setters validate each numeric component immediately.
		// Legacy callers keep their existing coarse error-stage behavior.
		if detailed && (int(v) < min || int(v) > max) {
			return 0, &ParseError{Kind: ParseOutOfRange}
		}
		return int(v), nil
	}
	literal := func(c byte, trim bool) error {
		if trim {
			s = strings.TrimLeftFunc(s, unicode.IsSpace)
		}
		if len(s) == 0 || s[0] != c {
			kind := ParseInvalid
			if len(s) == 0 {
				kind = ParseTooShort
			}
			return parseFailure(detailed, kind, ErrSyntax)
		}
		s = s[1:]
		return nil
	}
	year, e := read(4, true, -2147483648, 2147483647)
	if e != nil {
		return Time{}, e
	}
	if e = literal('-', true); e != nil {
		return Time{}, e
	}
	month, e := read(2, false, 1, 12)
	if e != nil {
		return Time{}, e
	}
	if e = literal('-', true); e != nil {
		return Time{}, e
	}
	day, e := read(2, false, 1, 31)
	if e != nil {
		return Time{}, e
	}
	if len(s) == 0 || (s[0] != 'T' && s[0] != 't' && s[0] != ' ') {
		kind := ParseInvalid
		if len(s) == 0 {
			kind = ParseTooShort
		}
		return Time{}, parseFailure(detailed, kind, ErrSyntax)
	}
	s = s[1:]
	hour, e := read(2, false, 0, 23)
	if e != nil {
		return Time{}, e
	}
	if e = literal(':', true); e != nil {
		return Time{}, e
	}
	minute, e := read(2, false, 0, 59)
	if e != nil {
		return Time{}, e
	}
	if e = literal(':', true); e != nil {
		return Time{}, e
	}
	second, e := read(2, false, 0, 60)
	if e != nil {
		return Time{}, e
	}
	var frac uint32
	if len(s) > 0 && s[0] == '.' {
		s = s[1:]
		end := 0
		for end < len(s) && s[end] >= '0' && s[end] <= '9' {
			end++
		}
		if detailed && end == 0 && len(s) > 0 {
			return Time{}, &ParseError{Kind: ParseInvalid}
		}
		frac, e = fractionNanosMode(s[:end], detailed)
		if e != nil {
			return Time{}, e
		}
		s = s[end:]
	}
	offset, e := parseOffsetMode(strings.TrimSpace(s), true, detailed)
	if e != nil {
		return Time{}, e
	}
	v, e := build(year, month, day, hour, minute, second, frac, offset)
	if e != nil {
		return Time{}, parseFailure(detailed, ParseOutOfRange, e)
	}
	return v, nil
}
