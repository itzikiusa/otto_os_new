package apiclient

import (
	"golang.org/x/text/encoding/htmlindex"
	"mime"
	"strings"
	"unicode/utf8"
)

// decodeLossy preserves source String::from_utf8_lossy grouping; unlike Go
// strings.ToValidUTF8, consecutive invalid leading bytes stay separate.
func decodeLossy(raw []byte) string {
	var decoded strings.Builder
	decoded.Grow(len(raw))
	for i := 0; i < len(raw); {
		r, n := utf8.DecodeRune(raw[i:])
		if r != utf8.RuneError || n != 1 {
			decoded.WriteRune(r)
			i += n
			continue
		}
		// Rust emits one replacement for a valid but incomplete encoding prefix,
		// and one per invalid leading byte. Go's decoder consumes one byte for both.
		width := 0
		b := raw[i]
		switch {
		case b >= 0xc2 && b <= 0xdf:
			width = 2
		case b >= 0xe0 && b <= 0xef:
			width = 3
		case b >= 0xf0 && b <= 0xf4:
			width = 4
		}
		consumed := 1
		for j := 1; j < width && i+j < len(raw); j++ {
			next := raw[i+j]
			if next < 0x80 || next > 0xbf {
				break
			}
			if j == 1 && ((b == 0xe0 && next < 0xa0) || (b == 0xed && next >= 0xa0) || (b == 0xf0 && next < 0x90) || (b == 0xf4 && next >= 0x90)) {
				break
			}
			consumed++
		}
		decoded.WriteRune(utf8.RuneError)
		i += consumed
	}
	return decoded.String()
}

func contentTypeCharset(contentType string) string {
	if contentType == "" {
		return ""
	}
	if _, params, err := mime.ParseMediaType(contentType); err == nil {
		if cs := strings.TrimSpace(params["charset"]); cs != "" {
			return cs
		}
	}
	parts := strings.Split(contentType, ";")
	for _, param := range parts[1:] {
		key, value, ok := strings.Cut(param, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), "charset") {
			return strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	return ""
}

// decodeBodyText decodes response bytes using the declared Content-Type charset
// (WHATWG Encoding Standard) and falls back to lossy UTF-8 when no charset is
// named, the charset is UTF-8, or the label is unknown.
func decodeBodyText(raw []byte, contentType string) string {
	if label := contentTypeCharset(contentType); label != "" {
		if enc, err := htmlindex.Get(label); err == nil {
			if name, err := htmlindex.Name(enc); err == nil && name != "utf-8" {
				if decoded, err := enc.NewDecoder().Bytes(raw); err == nil {
					return string(decoded)
				}
			}
		}
	}
	return decodeLossy(raw)
}
