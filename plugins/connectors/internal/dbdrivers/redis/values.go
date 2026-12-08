package redis

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (v value) stringValue() (string, bool) {
	v = v.unwrap()
	switch v.kind {
	case '+', '$', '=':
		if utf8.Valid(v.text) {
			return string(v.text), true
		}
	case ':':
		n, e := strconv.ParseInt(string(v.text), 10, 64)
		return strconv.FormatInt(n, 10), e == nil
	case ',':
		f, e := strconv.ParseFloat(string(v.text), 64)
		if e != nil {
			return "", false
		}
		return floatText(f), true
	}
	return "", false
}
func floatText(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "inf"
	}
	if math.IsInf(f, -1) {
		return "-inf"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}
func (v value) integer() (int64, bool) {
	v = v.unwrap()
	if v.kind == ',' {
		f, e := strconv.ParseFloat(string(v.text), 64)
		if e != nil {
			return 0, false
		}
		if math.IsNaN(f) {
			return 0, true
		}
		if f >= float64(math.MaxInt64) {
			return math.MaxInt64, true
		}
		if f <= float64(math.MinInt64) {
			return math.MinInt64, true
		}
		return int64(f), true
	}
	if v.kind != ':' && v.kind != '$' && v.kind != '+' {
		return 0, false
	}
	n, e := strconv.ParseInt(string(v.text), 10, 64)
	return n, e == nil
}
func (v value) serverError() error {
	v = v.unwrap()
	if v.kind == '-' || v.kind == '!' {
		return errors.New(serverErrorDisplay(string(v.text)))
	}
	return nil
}

var errorNames = map[string]string{"ERR": "ResponseError", "EXECABORT": "ExecAbort", "LOADING": "BusyLoading", "NOSCRIPT": "NoScript", "MOVED": "Moved", "ASK": "Ask", "TRYAGAIN": "TryAgain", "CLUSTERDOWN": "ClusterDown", "CROSSSLOT": "CrossSlot", "MASTERDOWN": "MasterDown", "READONLY": "ReadOnly", "NOTBUSY": "NotBusy", "NOSUB": "NoSub", "NOPERM": "NoPerm"}

func serverErrorDisplay(text string) string {
	code, detail, has := strings.Cut(text, " ")
	name, known := errorNames[code]
	if !known {
		name = rustDebugQuote(code)
	}
	if has {
		name += ": " + detail
	}
	return name
}
func rustDebugQuote(s string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range s {
		switch r {
		case 0:
			out.WriteString(`\0`)
		case '\t':
			out.WriteString(`\t`)
		case '\r':
			out.WriteString(`\r`)
		case '\n':
			out.WriteString(`\n`)
		case '\\':
			out.WriteString(`\\`)
		case '"':
			out.WriteString(`\"`)
		default:
			if unicode.IsControl(r) || !unicode.IsGraphic(r) {
				out.WriteString(`\u{`)
				out.WriteString(strconv.FormatInt(int64(r), 16))
				out.WriteByte('}')
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

// Match Rust String::from_utf8_lossy maximal subparts, including consecutive
// invalid starts (each replaced) versus a truncated valid prefix (one replacement).
func lossyUTF8(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	var out strings.Builder
	for len(raw) > 0 {
		r, n := utf8.DecodeRune(raw)
		if r != utf8.RuneError || n > 1 {
			out.Write(raw[:n])
			raw = raw[n:]
			continue
		}
		take := 1
		first := raw[0]
		want := 0
		if first >= 0xc2 && first <= 0xdf {
			want = 2
		} else if first >= 0xe0 && first <= 0xef {
			want = 3
		} else if first >= 0xf0 && first <= 0xf4 {
			want = 4
		}
		if want > 0 {
			for take < want && take < len(raw) {
				b := raw[take]
				if b < 0x80 || b > 0xbf {
					break
				}
				if take == 1 && (first == 0xe0 && b < 0xa0 || first == 0xed && b >= 0xa0 || first == 0xf0 && b < 0x90 || first == 0xf4 && b > 0x8f) {
					break
				}
				take++
			}
		}
		out.WriteRune(utf8.RuneError)
		raw = raw[take:]
	}
	return out.String()
}
