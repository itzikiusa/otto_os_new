package jsoncodec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

func decodeWellKnown(desc protoreflect.MessageDescriptor, raw []byte, resolver Resolver) (*dynamicpb.Message, int, *serdejson.Error) {
	message := dynamicpb.NewMessage(desc)
	name := string(desc.FullName())
	fields := desc.Fields()
	set := func(number protoreflect.FieldNumber, value protoreflect.Value) {
		message.Set(fields.ByNumber(number), value)
	}
	switch name {
	case "google.protobuf.Any":
		return decodeAny(desc, raw, resolver)
	case "google.protobuf.Struct":
		fd := fields.ByNumber(1)
		values := message.NewField(fd).Map()
		n, err := visitMap(raw, resolver, func(key string) (serdejson.Field, *serdejson.Error) {
			return serdejson.Field{Decode: func(raw []byte) (int, *serdejson.Error) {
				v, n, e := decodeScalar(fd.MapValue(), raw, resolver)
				if e == nil {
					values.Set(protoreflect.ValueOfString(key).MapKey(), v)
				}
				return n, e
			}}, nil
		})
		if err == nil {
			set(1, protoreflect.ValueOfMap(values))
		}
		return message, n, err
	case "google.protobuf.ListValue":
		v, n, e := decodeField(fields.ByNumber(1), raw, resolver)
		if e == nil {
			set(1, v)
		}
		return message, n, e
	case "google.protobuf.Value":
		trim := bytes.TrimLeft(raw, " \r\n\t")
		if len(trim) > 0 && (trim[0] == '{' || trim[0] == '[') {
			number := protoreflect.FieldNumber(5)
			if trim[0] == '[' {
				number = 6
			}
			fd := fields.ByNumber(number)
			child, n, e := decodeMessage(fd.Message(), raw, resolver)
			if e == nil {
				set(number, protoreflect.ValueOfMessage(child))
			}
			return message, n, e
		}
		value, n, e := fieldPrefix(raw, serdejson.Field{Kind: serdejson.Value}, resolver)
		if e != nil {
			return message, n, e
		}
		parsed, err := scalarInput(value)
		if err != nil {
			return message, n, locatedError(err.Error(), raw, n)
		}
		switch v := parsed.(type) {
		case nil:
			set(1, protoreflect.ValueOfEnum(0))
		case bool:
			set(4, protoreflect.ValueOfBool(v))
		case string:
			set(3, protoreflect.ValueOfString(v))
		case json.Number:
			f, _ := strconv.ParseFloat(string(v), 64)
			set(2, protoreflect.ValueOfFloat64(f))
		}
		return message, n, nil
	case "google.protobuf.Empty":
		n, e := visitMap(raw, resolver, func(key string) (serdejson.Field, *serdejson.Error) {
			return serdejson.Field{Decode: func(raw []byte) (int, *serdejson.Error) {
				_, n, e := fieldPrefix(raw, serdejson.Field{Kind: serdejson.IgnoredAny}, resolver)
				if e != nil {
					return n, e
				}
				return n, locatedError("unexpected value in map", raw, n+1)
			}}, nil
		})
		if e != nil {
			copy := *e
			copy.Message = strings.ReplaceAll(copy.Message, "expected a map", "expected an empty map")
			e = &copy
		}
		return message, n, e
	case "google.protobuf.Timestamp", "google.protobuf.Duration", "google.protobuf.FieldMask":
		value, n, e := fieldPrefix(raw, serdejson.Field{Kind: serdejson.String}, resolver)
		if e != nil {
			return message, n, e
		}
		var text string
		_ = json.Unmarshal(value, &text)
		switch name {
		case "google.protobuf.Timestamp":
			if err := validateTimestamp(text); err != nil {
				return message, n, locatedError(err.Error(), raw, n)
			}
			stamp, err := chronotime.ParseRFC3339(text)
			if err != nil {
				return message, n, locatedError("failed to parse RFC-3339 formatted timestamp", raw, n)
			}
			seconds, nanos := stamp.Unix(), int64(stamp.Nanosecond()%1000000000)
			if seconds < -62135596800 || seconds > 253402300799 {
				return message, n, locatedError("timestamp out of range", raw, n)
			}
			set(1, protoreflect.ValueOfInt64(seconds))
			set(2, protoreflect.ValueOfInt32(int32(nanos)))
		case "google.protobuf.Duration":
			seconds, nanos, ok := parseDuration(text)
			if !ok {
				return message, n, locatedError("failed to parse duration", raw, n)
			}
			if seconds < -315576000000 || seconds > 315576000000 {
				return message, n, locatedError("duration out of range", raw, n)
			}
			set(1, protoreflect.ValueOfInt64(seconds))
			set(2, protoreflect.ValueOfInt32(nanos))
		case "google.protobuf.FieldMask":
			list := message.NewField(fields.ByNumber(1)).List()
			if text != "" {
				for _, path := range strings.Split(text, ",") {
					var b strings.Builder
					for _, c := range path {
						if c == '_' {
							return message, n, locatedError("invalid field mask", raw, n)
						}
						if c >= 'A' && c <= 'Z' {
							b.WriteByte('_')
							c += 32
						}
						b.WriteRune(c)
					}
					list.Append(protoreflect.ValueOfString(b.String()))
				}
			}
			set(1, protoreflect.ValueOfList(list))
		}
		return message, n, nil
	default:
		v, n, e := decodeScalar(fields.ByNumber(1), raw, resolver)
		if e == nil {
			set(1, v)
		}
		return message, n, e
	}
}
func decodeAny(desc protoreflect.MessageDescriptor, raw []byte, resolver Resolver) (*dynamicpb.Message, int, *serdejson.Error) {
	message := dynamicpb.NewMessage(desc)
	var payload *dynamicpb.Message
	typeURL := ""
	hasType, hasValue := false, false
	buffered := map[string]any{}
	apply := func(key string, raw []byte) (int, *serdejson.Error) {
		if isWellKnown(string(payload.Descriptor().FullName())) {
			if key != "value" {
				return 0, dataError("unrecognized field name '" + key + "'")
			}
			child, n, e := decodeMessage(payload.Descriptor(), raw, resolver)
			if e == nil {
				payload = child
				hasValue = true
			}
			return n, e
		}
		field, e := messageField(payload, resolver, key)
		if e != nil {
			return 0, e
		}
		return field.Decode(raw)
	}
	n, e := visitMap(raw, resolver, func(key string) (serdejson.Field, *serdejson.Error) {
		if hasType {
			if key == "@type" {
				return serdejson.Field{}, dataError("unrecognized field name '@type'")
			}
			if isWellKnown(string(payload.Descriptor().FullName())) && key != "value" {
				return serdejson.Field{}, dataError("unrecognized field name '" + key + "'")
			}
			if !isWellKnown(string(payload.Descriptor().FullName())) {
				return messageField(payload, resolver, key)
			}
			return serdejson.Field{Decode: func(raw []byte) (int, *serdejson.Error) { return apply(key, raw) }}, nil
		}
		if key != "@type" {
			return serdejson.Field{Kind: serdejson.Value, Validate: func(raw json.RawMessage) error {
				value, err := orderedjson.Decode(raw)
				if err != nil {
					return err
				}
				buffered[key] = value
				return nil
			}}, nil
		}
		return serdejson.Field{Decode: func(raw []byte) (int, *serdejson.Error) {
			lexical, n, e := fieldPrefix(raw, serdejson.Field{Kind: serdejson.String}, resolver)
			if e != nil {
				return n, e
			}
			_ = json.Unmarshal(lexical, &typeURL)
			fail := func(err error, next bool) (int, *serdejson.Error) {
				position := n
				if next {
					position++
				}
				return n, locatedError(err.Error(), raw, position)
			}
			index := strings.LastIndexByte(typeURL, '/')
			if index < 0 {
				return fail(fmt.Errorf("unsupported type url '%s': missing at least one '/'", typeURL), false)
			}
			name := typeURL[index+1:]
			if resolver == nil {
				return fail(fmt.Errorf("message '%s' not found", name), false)
			}
			typ, err := resolver.FindMessageByName(protoreflect.FullName(name))
			if err != nil {
				return fail(fmt.Errorf("message '%s' not found", name), false)
			}
			payload = dynamicpb.NewMessage(typ.Descriptor())
			hasType = true
			for key, value := range buffered {
				if isWellKnown(name) {
					if key != "value" {
						return fail(fmt.Errorf("unrecognized field name '%s'", key), true)
					}
					decoded, err := bufferedMessage(payload.Descriptor(), value, resolver)
					if err != nil {
						return fail(err, true)
					}
					payload = decoded
					hasValue = true
				} else if err := bufferedField(payload, key, value, resolver); err != nil {
					return fail(err, true)
				}
			}
			buffered = nil
			return n, nil
		}}, nil
	})
	if e != nil {
		return message, n, e
	}
	if !hasType {
		return message, n, locatedError("missing field `@type`", raw, n)
	}
	if isWellKnown(string(payload.Descriptor().FullName())) && !hasValue {
		return message, n, locatedError("missing field `value`", raw, n)
	}
	wire, err := (proto.MarshalOptions{AllowPartial: true}).Marshal(payload)
	if err != nil {
		return message, n, locatedError(err.Error(), raw, n)
	}
	message.Set(desc.Fields().ByNumber(1), protoreflect.ValueOfString(typeURL))
	message.Set(desc.Fields().ByNumber(2), protoreflect.ValueOfBytes(wire))
	return message, n, nil
}
func parseDuration(text string) (int64, int32, bool) {
	if !strings.HasSuffix(text, "s") {
		return 0, 0, false
	}
	text = strings.TrimSuffix(text, "s")
	negative := strings.HasPrefix(text, "-")
	if negative {
		text = text[1:]
	}
	parts := strings.Split(text, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, 0, false
	}
	for _, part := range parts {
		if part == "" {
			return 0, 0, false
		}
		for _, c := range []byte(part) {
			if c < '0' || c > '9' {
				return 0, 0, false
			}
		}
	}
	seconds, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	nanos := int64(0)
	if len(parts) == 2 {
		fraction := parts[1]
		if len(fraction) > 9 {
			fraction = fraction[:9]
		}
		nanos, _ = strconv.ParseInt(fraction+strings.Repeat("0", 9-len(fraction)), 10, 32)
	}
	if negative {
		seconds = -seconds
		nanos = -nanos
	}
	return seconds, int32(nanos), true
}
func validateTimestamp(text string) error {
	bytes := []byte(text)
	i := 0
	char := func(c byte) bool {
		if i < len(bytes) && bytes[i] == c {
			i++
			return true
		}
		return false
	}
	digits := func(n int) bool {
		for j := 0; j < n; j++ {
			if i == len(bytes) || bytes[i] < '0' || bytes[i] > '9' {
				return false
			}
			i++
		}
		return true
	}
	found := func() string {
		if i == len(bytes) {
			return "end of string"
		}
		return "'" + strings.Trim(strconv.QuoteToASCII(string(bytes[i])), "\"") + "'"
	}
	if !(digits(4) && char('-') && digits(2) && char('-') && digits(2)) {
		return fmt.Errorf("invalid rfc3339 timestamp: invalid date")
	}
	if !char('T') {
		return fmt.Errorf("invalid rfc3339 timestamp: expected 'T' but found %s", found())
	}
	if !(digits(2) && char(':') && digits(2) && char(':') && digits(2)) {
		return fmt.Errorf("invalid rfc3339 timestamp: invalid time")
	}
	if char('.') {
		if !digits(1) {
			return fmt.Errorf("invalid rfc3339 timestamp: empty fractional seconds")
		}
		for i < len(bytes) && bytes[i] >= '0' && bytes[i] <= '9' {
			i++
		}
	}
	if char('+') || char('-') {
		if !(digits(2) && char(':') && digits(2)) {
			return fmt.Errorf("invalid rfc3339 timestamp: invalid offset")
		}
	} else if !char('Z') {
		return fmt.Errorf("invalid rfc3339 timestamp: expected 'Z', '+' or '-' but found %s", found())
	}
	if i < len(bytes) {
		return fmt.Errorf("invalid rfc3339 timestamp: expected end of string but found %s", found())
	}
	return nil
}
