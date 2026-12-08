package brokers

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"otto/internal/orderedjson"
	"strconv"
	"unicode"
	"unicode/utf8"
)

const (
	MaxRawBase64  = 256 * 1024
	PreviewBytes  = 2 * 1024
	MaxProtoDepth = 16
)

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
	if v, e := orderedjson.Decode(b); e == nil {
		switch v.(type) {
		case *orderedjson.Object, []any:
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
