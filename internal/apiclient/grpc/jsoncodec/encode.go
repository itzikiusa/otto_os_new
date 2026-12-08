// Package jsoncodec preserves prost-reflect's JSON mapping over official Go
// protobuf reflection and dynamic messages. Wire encoding stays in protobuf.
package jsoncodec

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"otto/internal/serdejson"
)

type Resolver interface {
	protoregistry.MessageTypeResolver
	protoregistry.ExtensionTypeResolver
}
type entry struct {
	key   string
	value any
}
type object []entry
type atom []byte

func Pretty(message proto.Message, resolver Resolver) (string, error) {
	value, err := messageValue(message.ProtoReflect(), resolver, false)
	if err != nil {
		var fallback bytes.Buffer
		if e := writeJSON(&fallback, object{{"error", "serialize response: " + err.Error()}}, false, 0); e != nil {
			return "", e
		}
		return fallback.String(), nil
	}
	var out bytes.Buffer
	if err = writeJSON(&out, value, true, 0); err != nil {
		return "", err
	}
	return out.String(), nil
}
func ValueJSON(message proto.Message, resolver Resolver) ([]byte, error) {
	value, err := messageValue(message.ProtoReflect(), resolver, true)
	if err != nil {
		return []byte("null"), nil
	}
	var out bytes.Buffer
	if err = writeJSON(&out, value, false, 0); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
func messageValue(m protoreflect.Message, resolver Resolver, materialized bool) (any, error) {
	name := string(m.Descriptor().FullName())
	field := func(n protoreflect.FieldNumber) protoreflect.Value { return m.Get(m.Descriptor().Fields().ByNumber(n)) }
	switch name {
	case "google.protobuf.Any":
		url := field(1).String()
		index := strings.LastIndexByte(url, '/')
		if index < 0 {
			return nil, fmt.Errorf("invalid type url '%s'", url)
		}
		messageName := url[index+1:]
		if resolver == nil {
			return nil, fmt.Errorf("message '%s' not found", messageName)
		}
		typ, err := resolver.FindMessageByName(protoreflect.FullName(messageName))
		if err != nil {
			return nil, fmt.Errorf("message '%s' not found", messageName)
		}
		payload, err := DecodeWire(typ.Descriptor(), field(2).Bytes(), resolver)
		if err != nil {
			return nil, fmt.Errorf("error decoding: %w", err)
		}
		value, err := messageValue(payload, resolver, materialized)
		if err != nil {
			return nil, err
		}
		result := object{{"@type", url}}
		if isWellKnown(messageName) {
			return append(result, entry{"value", value}), nil
		}
		return append(result, value.(object)...), nil
	case "google.protobuf.Timestamp":
		seconds, nanos := field(1).Int(), field(2).Int()
		if seconds < -62135596800 || seconds > 253402300799 || nanos < 0 || nanos > 999999999 {
			return nil, fmt.Errorf("timestamp out of range")
		}
		return formatTimestamp(seconds, nanos), nil
	case "google.protobuf.Duration":
		seconds, nanos := field(1).Int(), field(2).Int()
		if seconds < -315576000000 || seconds > 315576000000 || nanos < -999999999 || nanos > 999999999 || seconds < 0 && nanos > 0 || seconds > 0 && nanos < 0 {
			return nil, fmt.Errorf("duration out of range")
		}
		return formatDuration(seconds, nanos), nil
	case "google.protobuf.Struct":
		values := field(1).Map()
		keys := []string{}
		values.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool { keys = append(keys, k.String()); return true })
		sort.Strings(keys)
		result := object{}
		for _, key := range keys {
			value, err := messageValue(values.Get(protoreflect.ValueOfString(key).MapKey()).Message(), resolver, materialized)
			if err != nil {
				return nil, err
			}
			result = append(result, entry{key, value})
		}
		return result, nil
	case "google.protobuf.ListValue":
		list := field(1).List()
		result := []any{}
		for i := 0; i < list.Len(); i++ {
			value, err := messageValue(list.Get(i).Message(), resolver, materialized)
			if err != nil {
				return nil, err
			}
			result = append(result, value)
		}
		return result, nil
	case "google.protobuf.Value":
		selected := m.WhichOneof(m.Descriptor().Oneofs().ByName("kind"))
		if selected == nil {
			return nil, nil
		}
		if selected.Number() == 1 {
			return nil, nil
		}
		if selected.Number() == 2 && (math.IsInf(m.Get(selected).Float(), 0) || math.IsNaN(m.Get(selected).Float())) {
			return nil, fmt.Errorf("cannot serialize non-finite double in google.protobuf.Value")
		}
		return scalarValue(selected, m.Get(selected), resolver, materialized)
	case "google.protobuf.Empty":
		return object{}, nil
	case "google.protobuf.FieldMask":
		list := field(1).List()
		paths := []string{}
		for i := 0; i < list.Len(); i++ {
			path := list.Get(i).String()
			var b strings.Builder
			upper := false
			for _, c := range path {
				if c == '_' {
					upper = true
					continue
				}
				if upper && c >= 'a' && c <= 'z' {
					c -= 32
				}
				upper = false
				b.WriteRune(c)
			}
			paths = append(paths, b.String())
		}
		return strings.Join(paths, ","), nil
	case "google.protobuf.FloatValue", "google.protobuf.DoubleValue", "google.protobuf.Int32Value", "google.protobuf.Int64Value", "google.protobuf.UInt32Value", "google.protobuf.UInt64Value", "google.protobuf.BoolValue", "google.protobuf.StringValue", "google.protobuf.BytesValue":
		descriptor := m.Descriptor().Fields().ByNumber(1)
		if descriptor.Kind() == protoreflect.FloatKind || descriptor.Kind() == protoreflect.DoubleKind {
			v := field(1).Float()
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, nil
			}
		}
		return scalarValue(descriptor, field(1), resolver, materialized)
	}
	fields := []protoreflect.FieldDescriptor{}
	m.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		fields = append(fields, fd)
		return true
	})
	sort.Slice(fields, func(i, j int) bool { return fields[i].Number() < fields[j].Number() })
	result := object{}
	for _, fd := range fields {
		value := m.Get(fd)
		if !fd.HasPresence() && !fd.IsList() && !fd.IsMap() && (fd.Kind() == protoreflect.FloatKind || fd.Kind() == protoreflect.DoubleKind) && value.Float() == 0 {
			continue
		}
		var converted any
		var err error
		if fd.IsMap() {
			keys := []protoreflect.MapKey{}
			values := value.Map()
			values.Range(func(k protoreflect.MapKey, _ protoreflect.Value) bool { keys = append(keys, k); return true })
			sort.Slice(keys, func(i, j int) bool { return mapKeyString(keys[i]) < mapKeyString(keys[j]) })
			mapped := object{}
			for _, key := range keys {
				child, e := scalarValue(fd.MapValue(), values.Get(key), resolver, materialized)
				if e != nil {
					return nil, e
				}
				mapped = append(mapped, entry{mapKeyString(key), child})
			}
			converted = mapped
		} else if fd.IsList() {
			list := value.List()
			items := []any{}
			for i := 0; i < list.Len(); i++ {
				child, e := scalarValue(fd, list.Get(i), resolver, materialized)
				if e != nil {
					return nil, e
				}
				items = append(items, child)
			}
			converted = items
		} else {
			converted, err = scalarValue(fd, value, resolver, materialized)
			if err != nil {
				return nil, err
			}
		}
		key := fd.JSONName()
		if fd.IsExtension() {
			key = "[" + string(fd.FullName()) + "]"
		}
		result = append(result, entry{key, converted})
	}
	return result, nil
}
func scalarValue(fd protoreflect.FieldDescriptor, v protoreflect.Value, resolver Resolver, materialized bool) (any, error) {
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return messageValue(v.Message(), resolver, materialized)
	case protoreflect.BoolKind:
		return v.Bool(), nil
	case protoreflect.StringKind:
		return v.String(), nil
	case protoreflect.BytesKind:
		return base64.StdEncoding.EncodeToString(v.Bytes()), nil
	case protoreflect.EnumKind:
		if fd.Enum().FullName() == "google.protobuf.NullValue" {
			return nil, nil
		}
		if name := fd.Enum().Values().ByNumber(v.Enum()); name != nil {
			return string(name.Name()), nil
		}
		return atom(strconv.AppendInt(nil, int64(v.Enum()), 10)), nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return strconv.FormatInt(v.Int(), 10), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return strconv.FormatUint(v.Uint(), 10), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return atom(strconv.AppendInt(nil, v.Int(), 10)), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return atom(strconv.AppendUint(nil, v.Uint(), 10)), nil
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		f := v.Float()
		if math.IsNaN(f) {
			return "NaN", nil
		}
		if math.IsInf(f, 1) {
			return "Infinity", nil
		}
		if math.IsInf(f, -1) {
			return "-Infinity", nil
		}
		if fd.Kind() == protoreflect.FloatKind && !materialized {
			return atom(float32JSON(float32(f))), nil
		}
		return atom(serdejson.MarshalFloat64(f)), nil
	}
	return nil, fmt.Errorf("unsupported protobuf kind %s", fd.Kind())
}
func mapKeyString(v protoreflect.MapKey) string {
	switch v.Interface().(type) {
	case string:
		return v.String()
	case bool:
		return strconv.FormatBool(v.Bool())
	case int32, int64:
		return strconv.FormatInt(v.Int(), 10)
	default:
		return strconv.FormatUint(v.Uint(), 10)
	}
}
func formatTimestamp(seconds, nanos int64) string {
	base := time.Unix(seconds, 0).UTC().Format("2006-01-02T15:04:05")
	if nanos == 0 {
		return base + "Z"
	}
	precision := 9
	if nanos%1000000 == 0 {
		precision = 3
	} else if nanos%1000 == 0 {
		precision = 6
	}
	return base + "." + fmt.Sprintf("%09d", nanos)[:precision] + "Z"
}
func formatDuration(seconds, nanos int64) string {
	sign := ""
	if seconds < 0 || nanos < 0 {
		sign = "-"
		seconds = -seconds
		nanos = -nanos
	}
	base := sign + strconv.FormatInt(seconds, 10)
	if nanos == 0 {
		return base + "s"
	}
	precision := 9
	if nanos%1000000 == 0 {
		precision = 3
	} else if nanos%1000 == 0 {
		precision = 6
	}
	return base + "." + fmt.Sprintf("%09d", nanos)[:precision] + "s"
}
func float32JSON(value float32) []byte {
	s := strconv.FormatFloat(float64(value), 'e', -1, 32)
	parts := strings.Split(s, "e")
	exponent, _ := strconv.Atoi(parts[1])
	if exponent < -6 || exponent > 12 {
		if exponent >= 0 {
			return []byte(parts[0] + "e+" + strconv.Itoa(exponent))
		}
		return []byte(parts[0] + "e" + strconv.Itoa(exponent))
	}
	sign := ""
	digits := parts[0]
	if strings.HasPrefix(digits, "-") {
		sign = "-"
		digits = digits[1:]
	}
	digits = strings.ReplaceAll(digits, ".", "")
	point := exponent + 1
	if point <= 0 {
		return []byte(sign + "0." + strings.Repeat("0", -point) + digits)
	}
	if point >= len(digits) {
		return []byte(sign + digits + strings.Repeat("0", point-len(digits)) + ".0")
	}
	return []byte(sign + digits[:point] + "." + digits[point:])
}
func writeJSON(out *bytes.Buffer, value any, pretty bool, depth int) error {
	indent := func(d int) { out.WriteString(strings.Repeat("  ", d)) }
	separator := func(index int) {
		if index > 0 {
			out.WriteByte(',')
		}
		if pretty {
			out.WriteByte('\n')
			indent(depth + 1)
		}
	}
	switch v := value.(type) {
	case nil:
		out.WriteString("null")
	case atom:
		out.Write(v)
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case string:
		if !utf8.ValidString(v) {
			return fmt.Errorf("invalid UTF-8 protobuf string")
		}
		out.WriteByte('"')
		for _, c := range v {
			switch c {
			case '"', '\\':
				out.WriteByte('\\')
				out.WriteRune(c)
			case '\b':
				out.WriteString(`\b`)
			case '\t':
				out.WriteString(`\t`)
			case '\n':
				out.WriteString(`\n`)
			case '\f':
				out.WriteString(`\f`)
			case '\r':
				out.WriteString(`\r`)
			default:
				if c < 0x20 {
					fmt.Fprintf(out, `\u%04x`, c)
				} else {
					out.WriteRune(c)
				}
			}
		}
		out.WriteByte('"')
	case object:
		out.WriteByte('{')
		for i, e := range v {
			separator(i)
			if err := writeJSON(out, e.key, false, depth+1); err != nil {
				return err
			}
			out.WriteByte(':')
			if pretty {
				out.WriteByte(' ')
			}
			if err := writeJSON(out, e.value, pretty, depth+1); err != nil {
				return err
			}
		}
		if pretty && len(v) > 0 {
			out.WriteByte('\n')
			indent(depth)
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, item := range v {
			separator(i)
			if err := writeJSON(out, item, pretty, depth+1); err != nil {
				return err
			}
		}
		if pretty && len(v) > 0 {
			out.WriteByte('\n')
			indent(depth)
		}
		out.WriteByte(']')
	default:
		return fmt.Errorf("invalid protobuf JSON render value %T", value)
	}
	return nil
}
func isWellKnown(name string) bool {
	switch name {
	case "google.protobuf.Any", "google.protobuf.Timestamp", "google.protobuf.Duration", "google.protobuf.Struct", "google.protobuf.ListValue", "google.protobuf.Value", "google.protobuf.Empty", "google.protobuf.FieldMask", "google.protobuf.FloatValue", "google.protobuf.DoubleValue", "google.protobuf.Int32Value", "google.protobuf.Int64Value", "google.protobuf.UInt32Value", "google.protobuf.UInt64Value", "google.protobuf.BoolValue", "google.protobuf.StringValue", "google.protobuf.BytesValue":
		return true
	}
	return false
}
