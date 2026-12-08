package native

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-connectors/internal/orderedjson"
)

const (
	MaxRawBase64  = 256 * 1024
	PreviewBytes  = 2 * 1024
	MaxProtoDepth = 16
)

type DecodedPayload struct {
	Format    string  `json:"format"`
	Text      string  `json:"text"`
	SchemaID  *int32  `json:"schema_id,omitempty"`
	RawBase64 *string `json:"raw_base64,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
	Notice    *string `json:"notice,omitempty"`
}

func rawFor(b []byte) *string {
	if len(b) > MaxRawBase64 {
		return nil
	}
	s := base64.StdEncoding.EncodeToString(b)
	return &s
}
func texty(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return false
		}
	}
	return true
}
func pretty(v any) (string, error) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		return "", e
	}
	var out bytes.Buffer
	if e = json.Indent(&out, raw, "", "  "); e != nil {
		return string(raw), nil
	}
	return out.String(), nil
}
func payload(format, text string, b []byte) DecodedPayload {
	return DecodedPayload{Format: format, Text: text, RawBase64: rawFor(b)}
}
func asHex(b []byte) DecodedPayload { return payload("hex", hex.EncodeToString(b), b) }
func asString(b []byte) DecodedPayload {
	if utf8.Valid(b) && texty(string(b)) {
		return payload("string", string(b), b)
	}
	return asHex(b)
}

// DecodePayload distinguishes nil (absent/tombstone) from a present empty slice.
// Registry-backed Avro is decoded by the caller; Avro here follows source Auto.
func DecodePayload(b []byte, requested ValueFormat) DecodedPayload {
	if b == nil {
		return DecodedPayload{Format: "null"}
	}
	switch requested {
	case Hex:
		return asHex(b)
	case Base64:
		return payload("base64", base64.StdEncoding.EncodeToString(b), b)
	case UTF8:
		return asString(b)
	case JSON:
		if v, e := orderedjson.Decode(b); e == nil {
			if text, e := pretty(v); e == nil {
				return payload("json", text, b)
			}
		}
		return asString(b)
	case Protobuf:
		if v, ok := ProtobufWireToJSON(b); ok {
			text, _ := pretty(v)
			return payload("protobuf", text, b)
		}
		return asHex(b)
	}
	if head := bytes.TrimLeft(b, " \t\n\r\f"); len(head) > 0 && (head[0] == '{' || head[0] == '[') {
		if v, e := orderedjson.Decode(b); e == nil {
			text, _ := pretty(v)
			return payload("json", text, b)
		}
	}
	if utf8.Valid(b) && texty(string(b)) {
		return payload("string", string(b), b)
	}
	if v, ok := ProtobufWireToJSON(b); ok {
		text, _ := pretty(v)
		return payload("protobuf", text, b)
	}
	return asHex(b)
}

// AvroPayload wraps an already materialized source JSON value. Invalid Go-only
// values return an error rather than silently substituting a successful result.
func AvroPayload(value any, schemaID int32, raw []byte) (DecodedPayload, error) {
	text, e := pretty(value)
	if e != nil {
		return DecodedPayload{}, e
	}
	p := payload("avro", text, raw)
	p.SchemaID = &schemaID
	return p, nil
}

// UndecodedSchemaPayload exposes the body and preserves the original framed
// bytes for Registry schemas whose format the viewer does not apply.
func UndecodedSchemaPayload(schemaType string, schemaID int32, body, raw []byte) DecodedPayload {
	label := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}, schemaType)
	switch label {
	case "JSON":
		label = "JSON Schema"
	case "PROTOBUF":
		label = "Protobuf"
	}
	if body == nil {
		body = []byte{}
	}
	p := DecodePayload(body, Auto)
	p.SchemaID = &schemaID
	p.RawBase64 = rawFor(raw)
	notice := fmt.Sprintf("Schema %d is %s; only Avro is decoded, so this is the raw payload.", schemaID, label)
	p.Notice = &notice
	return p
}
func ConfluentFrame(b []byte) (int32, []byte, bool) {
	if len(b) < 5 || b[0] != 0 {
		return 0, nil, false
	}
	return int32(binary.BigEndian.Uint32(b[1:5])), b[5:], true
}
func readVarint(b []byte, pos *int) (uint64, bool) {
	var value uint64
	var shift uint
	for {
		if *pos >= len(b) || shift >= 64 {
			return 0, false
		}
		v := b[*pos]
		*pos++
		value |= uint64(v&127) << shift
		if v&128 == 0 {
			return value, true
		}
		shift += 7
	}
}
func ProtobufWireToJSON(b []byte) (*orderedjson.Object, bool) { return decodeProto(b, 0) }
func decodeProto(b []byte, depth int) (*orderedjson.Object, bool) {
	if depth > MaxProtoDepth || len(b) == 0 {
		return nil, false
	}
	out := orderedjson.New()
	pos := 0
	for pos < len(b) {
		tag, ok := readVarint(b, &pos)
		if !ok || tag>>3 == 0 {
			return nil, false
		}
		var v any
		switch tag & 7 {
		case 0:
			n, ok := readVarint(b, &pos)
			if !ok {
				return nil, false
			}
			v = n
		case 1:
			if len(b)-pos < 8 {
				return nil, false
			}
			v = binary.LittleEndian.Uint64(b[pos : pos+8])
			pos += 8
		case 5:
			if len(b)-pos < 4 {
				return nil, false
			}
			v = binary.LittleEndian.Uint32(b[pos : pos+4])
			pos += 4
		case 2:
			n, ok := readVarint(b, &pos)
			if !ok || n > uint64(len(b)-pos) {
				return nil, false
			}
			sub := b[pos : pos+int(n)]
			pos += int(n)
			if utf8.Valid(sub) && texty(string(sub)) {
				v = string(sub)
			} else if nested, ok := decodeProto(sub, depth+1); ok {
				v = nested
			} else {
				raw := orderedjson.New()
				raw.Set("@bytes_b64", base64.StdEncoding.EncodeToString(sub))
				v = raw
			}
		default:
			return nil, false
		}
		key := strconv.FormatUint(tag>>3, 10)
		if old, ok := out.Get(key); ok {
			if a, ok := old.([]any); ok {
				out.Set(key, append(a, v))
			} else {
				out.Set(key, []any{old, v})
			}
		} else {
			out.Set(key, v)
		}
	}
	return out, out.Len() > 0
}

// DecodePayloadPreview avoids materializing whole text previews and encoding
// raw copies of large values. The detail view can still fetch the full value.
func DecodePayloadPreview(b []byte, requested ValueFormat) DecodedPayload {
	if len(b) <= PreviewBytes*3/4 {
		p := DecodePayload(b, requested)
		ToPreview(&p)
		return p
	}
	preview := func(format, text string) DecodedPayload {
		return DecodedPayload{Format: format, Text: text, Truncated: true}
	}
	hexPreview := func() DecodedPayload {
		return preview("hex", hex.EncodeToString(b[:min(len(b), PreviewBytes/2)]))
	}
	switch requested {
	case Hex:
		return hexPreview()
	case Base64:
		return preview("base64", base64.StdEncoding.EncodeToString(b[:PreviewBytes*3/4]))
	case UTF8:
		if head, ok := textPrefix(b); ok {
			return preview("string", head)
		}
		return hexPreview()
	case Protobuf:
		// Decode Protobuf below without first testing whether it looks like text.
	default:
		if head, ok := textPrefix(b); ok {
			trimmed := strings.TrimLeftFunc(head, unicode.IsSpace)
			tail := bytes.TrimRight(b, " \t\n\r\f")
			if len(trimmed) > 0 && len(tail) > 0 {
				first, last := trimmed[0], tail[len(tail)-1]
				if first == '{' && last == '}' || first == '[' && last == ']' {
					return preview("json", head)
				}
			}
			return preview("string", head)
		}
	}
	if obj, ok := ProtobufWireToJSON(b); ok {
		text, _ := pretty(obj)
		p := preview("protobuf", text)
		ToPreview(&p)
		return p
	}
	return hexPreview()
}

func textPrefix(b []byte) (string, bool) {
	head := b[:min(len(b), PreviewBytes)]
	for i := 0; i < len(head); {
		r, width := utf8.DecodeRune(head[i:])
		if r == utf8.RuneError && width == 1 {
			if utf8.FullRune(head[i:]) {
				return "", false
			}
			head = head[:i]
			break
		}
		i += width
	}
	text := string(head)
	return text, texty(text)
}

func ToPreview(p *DecodedPayload) {
	rawBig := p.RawBase64 != nil && len(*p.RawBase64) > PreviewBytes
	if len(p.Text) <= PreviewBytes && !rawBig {
		return
	}
	if len(p.Text) > PreviewBytes {
		cut := PreviewBytes
		for cut > 0 && !utf8.RuneStart(p.Text[cut]) {
			cut--
		}
		p.Text = p.Text[:cut]
	}
	p.RawBase64 = nil
	p.Truncated = true
}
