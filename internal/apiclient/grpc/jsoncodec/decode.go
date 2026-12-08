package jsoncodec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"otto/internal/orderedjson"
	"otto/internal/rustfloat"
	"otto/internal/serdejson"
)

func Decode(desc protoreflect.MessageDescriptor, raw []byte, resolver Resolver) (*dynamicpb.Message, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	message, _, err := decodeMessage(desc, raw, &decodeScope{Resolver: resolver})
	if err != nil {
		return nil, fmt.Errorf("%s", err.Plain())
	}
	return message, nil
}
func decodeMessage(desc protoreflect.MessageDescriptor, raw []byte, resolver Resolver) (*dynamicpb.Message, int, *serdejson.Error) {
	if messageContainer(desc, raw) {
		leave, e := enterContainer(raw, resolver)
		if e != nil {
			return nil, 0, e
		}
		defer leave()
	}
	if isWellKnown(string(desc.FullName())) {
		return decodeWellKnown(desc, raw, resolver)
	}
	message := dynamicpb.NewMessage(desc)
	n, err := decodeFields(message, raw, resolver)
	return message, n, err
}
func decodeFields(message *dynamicpb.Message, raw []byte, resolver Resolver) (int, *serdejson.Error) {
	return visitMap(raw, resolver, func(key string) (serdejson.Field, *serdejson.Error) { return messageField(message, resolver, key) })
}
func messageField(message *dynamicpb.Message, resolver Resolver, key string) (serdejson.Field, *serdejson.Error) {
	fields := message.Descriptor().Fields()
	fd := fields.ByJSONName(key)
	if fd == nil {
		fd = fields.ByName(protoreflect.Name(key))
	}
	if fd == nil && resolver != nil && strings.HasPrefix(key, "[") && strings.HasSuffix(key, "]") {
		if extension, e := resolver.FindExtensionByName(protoreflect.FullName(key[1 : len(key)-1])); e == nil {
			candidate := extension.TypeDescriptor()
			if candidate.ContainingMessage().FullName() == message.Descriptor().FullName() {
				fd = candidate
			}
		}
	}
	if fd == nil {
		return serdejson.Field{}, dataError("unrecognized field name '" + key + "'")
	}
	return serdejson.Field{Decode: func(raw []byte) (int, *serdejson.Error) {
		if !nullKind(fd) {
			if atom, n, e := nullPrefix(raw, resolver); atom {
				return n, e
			}
		}
		value, n, err := decodeField(fd, raw, resolver)
		if err != nil {
			return n, err
		}
		if oneof := fd.ContainingOneof(); oneof != nil && message.WhichOneof(oneof) != nil {
			return n, locatedError("multiple fields provided for oneof '"+string(oneof.Name())+"'", raw, n+1)
		}
		if !fd.HasPresence() && !fd.IsList() && !fd.IsMap() && (fd.Kind() == protoreflect.FloatKind || fd.Kind() == protoreflect.DoubleKind) && value.Float() == 0 {
			message.Clear(fd)
		} else {
			message.Set(fd, value)
		}
		return n, nil
	}}, nil
}
func nullPrefix(raw []byte, resolver Resolver) (bool, int, *serdejson.Error) {
	trim := bytes.TrimLeft(raw, " \r\n\t")
	if len(trim) > 0 && trim[0] == 'n' {
		_, n, e := fieldPrefix(raw, serdejson.Field{Kind: serdejson.Value}, resolver)
		return true, n, e
	}
	return false, 0, nil
}
func decodeField(fd protoreflect.FieldDescriptor, raw []byte, resolver Resolver) (protoreflect.Value, int, *serdejson.Error) {
	if fd.IsList() {
		trim := bytes.TrimLeft(raw, " \r\n\t")
		if len(trim) > 0 && trim[0] == '[' {
			leave, e := enterContainer(raw, resolver)
			if e != nil {
				return protoreflect.Value{}, 0, e
			}
			defer leave()
		}
		list := dynamicpb.NewMessage(fd.ContainingMessage()).NewField(fd).List()
		_, n, err := serdejson.DecodeFieldPrefixAtDepth(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Decode: func(raw []byte) (int, *serdejson.Error) {
			v, n, e := decodeScalar(fd, raw, resolver)
			if e == nil {
				list.Append(v)
			}
			return n, e
		}}}, max(0, containerDepth(resolver)-1))
		if err != nil {
			copy := *err
			copy.Message = strings.ReplaceAll(copy.Message, "expected a sequence", "expected a list")
			err = &copy
		}
		return protoreflect.ValueOfList(list), n, err
	}
	if fd.IsMap() {
		trim := bytes.TrimLeft(raw, " \r\n\t")
		if len(trim) > 0 && trim[0] == '{' {
			leave, e := enterContainer(raw, resolver)
			if e != nil {
				return protoreflect.Value{}, 0, e
			}
			defer leave()
		}
		mapped := dynamicpb.NewMessage(fd.ContainingMessage()).NewField(fd).Map()
		n, err := visitMap(raw, resolver, func(key string) (serdejson.Field, *serdejson.Error) {
			mapKey, e := decodeMapKey(fd.MapKey(), key)
			if e != nil {
				return serdejson.Field{}, dataError(e.Error())
			}
			return serdejson.Field{Decode: func(raw []byte) (int, *serdejson.Error) {
				v, n, e := decodeScalar(fd.MapValue(), raw, resolver)
				if e == nil {
					mapped.Set(mapKey, v)
				}
				return n, e
			}}, nil
		})
		return protoreflect.ValueOfMap(mapped), n, err
	}
	return decodeScalar(fd, raw, resolver)
}
func decodeScalar(fd protoreflect.FieldDescriptor, raw []byte, resolver Resolver) (protoreflect.Value, int, *serdejson.Error) {
	if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
		message, n, e := decodeMessage(fd.Message(), raw, resolver)
		if e != nil {
			return protoreflect.Value{}, n, e
		}
		return protoreflect.ValueOfMessage(message), n, nil
	}
	expected := scalarExpectation(fd)
	trim := bytes.TrimLeft(raw, " \r\n\t")
	if len(trim) > 0 && (trim[0] == '[' || trim[0] == '{') {
		actual := "sequence"
		if trim[0] == '{' {
			actual = "map"
		}
		pos := len(raw) - len(trim)
		return protoreflect.Value{}, pos, locatedError("invalid type: "+actual+", expected "+expected, raw, pos)
	}
	lexical, n, err := fieldPrefix(raw, serdejson.Field{Kind: serdejson.Value}, resolver)
	if err != nil {
		return protoreflect.Value{}, n, err
	}
	value, e := scalarInput(lexical)
	if e != nil {
		return protoreflect.Value{}, n, locatedError(e.Error(), raw, n)
	}
	converted, e := convertScalar(fd, value)
	if e != nil {
		if _, ok := e.(*invalidType); ok {
			e = fmt.Errorf("invalid type: %s, expected %s", unexpected(value), expected)
		}
		return protoreflect.Value{}, n, locatedError(e.Error(), raw, n)
	}
	return converted, n, nil
}
func scalarInput(raw []byte) (any, error) {
	trim := bytes.TrimSpace(raw)
	if len(trim) > 0 && (trim[0] == '-' || trim[0] >= '0' && trim[0] <= '9') {
		return serdejson.NormalizeNumber(string(trim))
	}
	var value any
	err := json.Unmarshal(trim, &value)
	return value, err
}

type invalidType struct{}

func (*invalidType) Error() string { return "invalid type" }
func convertScalar(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	switch fd.Kind() {
	case protoreflect.StringKind:
		if s, ok := v.(string); ok {
			return protoreflect.ValueOfString(s), nil
		}
	case protoreflect.BoolKind:
		if b, ok := v.(bool); ok {
			return protoreflect.ValueOfBool(b), nil
		}
	case protoreflect.BytesKind:
		if s, ok := v.(string); ok {
			value, err := decodeBytes(s)
			return protoreflect.ValueOfBytes(value), err
		}
	case protoreflect.DoubleKind, protoreflect.FloatKind:
		f, ok := numberFloat(v)
		if s, stringValue := v.(string); stringValue {
			if fd.Kind() == protoreflect.FloatKind {
				f, ok = parseFloat32(s)
			} else {
				f, ok = rustfloat.Parse(s)
			}
			if !ok {
				return protoreflect.Value{}, fmt.Errorf("invalid float literal")
			}
		}
		if !ok {
			return protoreflect.Value{}, &invalidType{}
		}
		if fd.Kind() == protoreflect.FloatKind {
			if _, isString := v.(string); !isString && (f < -math.MaxFloat32 || f > math.MaxFloat32) {
				return protoreflect.Value{}, fmt.Errorf("float value out of range")
			}
			return protoreflect.ValueOfFloat32(float32(f)), nil
		}
		return protoreflect.ValueOfFloat64(f), nil
	case protoreflect.EnumKind:
		if fd.Enum().FullName() == "google.protobuf.NullValue" {
			if v == nil || v == "NULL_VALUE" {
				return protoreflect.ValueOfEnum(0), nil
			}
			return protoreflect.Value{}, fmt.Errorf("expected null")
		}
		if name, ok := v.(string); ok {
			enum := fd.Enum().Values().ByName(protoreflect.Name(name))
			if enum == nil {
				return protoreflect.Value{}, fmt.Errorf("unrecognized enum value '%s'", name)
			}
			return protoreflect.ValueOfEnum(enum.Number()), nil
		}
		if number, ok := v.(json.Number); ok && strings.ContainsAny(string(number), ".eE") {
			return protoreflect.Value{}, &invalidType{}
		}
		if _, ok := v.(float64); ok {
			return protoreflect.Value{}, &invalidType{}
		}
		number, err := signedInteger(v, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfEnum(protoreflect.EnumNumber(number)), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		integer, err := signedInteger(v, 32)
		return protoreflect.ValueOfInt32(int32(integer)), err
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		integer, err := signedInteger(v, 64)
		return protoreflect.ValueOfInt64(integer), err
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		integer, err := unsignedInteger(v, 32)
		return protoreflect.ValueOfUint32(uint32(integer)), err
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		integer, err := unsignedInteger(v, 64)
		return protoreflect.ValueOfUint64(integer), err
	}
	return protoreflect.Value{}, &invalidType{}
}
func signedInteger(v any, bits int) (int64, error) {
	if s, ok := v.(string); ok {
		n, e := strconv.ParseInt(s, 10, bits)
		if e != nil {
			return 0, parseIntError(s, e, true)
		}
		return n, nil
	}
	number, ok := v.(json.Number)
	f, materialized := v.(float64)
	if !ok && !materialized {
		return 0, &invalidType{}
	}
	if materialized || strings.ContainsAny(string(number), ".eE") {
		if !materialized {
			f, _ = strconv.ParseFloat(string(number), 64)
		}
		if math.Trunc(f) != f {
			return 0, fmt.Errorf("expected integer value")
		}
		low, high := float64(math.MinInt64), float64(math.MaxInt64)
		if bits == 32 {
			low, high = math.MinInt32, math.MaxInt32
		}
		if f < low || f > high {
			return 0, fmt.Errorf("float value out of range")
		}
		if bits == 64 && f >= float64(math.MaxInt64) {
			return math.MaxInt64, nil
		}
		return int64(f), nil
	}
	n, e := strconv.ParseInt(string(number), 10, bits)
	if e != nil {
		return 0, fmt.Errorf("out of range integral type conversion attempted")
	}
	return n, nil
}
func unsignedInteger(v any, bits int) (uint64, error) {
	if s, ok := v.(string); ok {
		original := s
		if strings.HasPrefix(s, "+") {
			s = s[1:]
		}
		n, e := strconv.ParseUint(s, 10, bits)
		if e != nil {
			return 0, parseIntError(original, e, false)
		}
		return n, nil
	}
	number, ok := v.(json.Number)
	f, materialized := v.(float64)
	if !ok && !materialized {
		return 0, &invalidType{}
	}
	if materialized || strings.ContainsAny(string(number), ".eE") {
		if !materialized {
			f, _ = strconv.ParseFloat(string(number), 64)
		}
		if math.Trunc(f) != f {
			return 0, fmt.Errorf("expected integer value")
		}
		high := float64(math.MaxUint64)
		if bits == 32 {
			high = math.MaxUint32
		}
		if f < 0 || f > high {
			return 0, fmt.Errorf("float value out of range")
		}
		if bits == 64 && f >= float64(math.MaxUint64) {
			return math.MaxUint64, nil
		}
		return uint64(f), nil
	}
	n, e := strconv.ParseUint(string(number), 10, bits)
	if e != nil {
		if strings.HasPrefix(string(number), "-") {
			return 0, fmt.Errorf("number too small to fit in target type")
		}
		return 0, fmt.Errorf("out of range integral type conversion attempted")
	}
	return n, nil
}
func parseIntError(s string, e error, signed bool) error {
	if s == "" {
		return fmt.Errorf("cannot parse integer from empty string")
	}
	if n, ok := e.(*strconv.NumError); ok && n.Err == strconv.ErrRange {
		if strings.HasPrefix(s, "-") {
			return fmt.Errorf("number too small to fit in target type")
		}
		return fmt.Errorf("number too large to fit in target type")
	}
	return fmt.Errorf("invalid digit found in string")
}
func numberFloat(v any) (float64, bool) {
	if f, ok := v.(float64); ok {
		// Buffered values already carry source-selected IEEE bits. Do not
		// serialize or normalize them as another decimal number.
		return f, true
	}
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, e := strconv.ParseFloat(string(n), 64)
	return f, e == nil
}
func parseFloat32(s string) (float64, bool) {
	if _, ok := rustfloat.Parse(s); !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 32)
	if err != nil {
		if n, ok := err.(*strconv.NumError); !ok || n.Err != strconv.ErrRange {
			return 0, false
		}
	}
	return v, true
}
func decodeMapKey(fd protoreflect.FieldDescriptor, key string) (protoreflect.MapKey, error) {
	v, err := convertScalar(fd, key)
	if fd.Kind() == protoreflect.BoolKind {
		if key == "true" {
			return protoreflect.ValueOfBool(true).MapKey(), nil
		}
		if key == "false" {
			return protoreflect.ValueOfBool(false).MapKey(), nil
		}
		return protoreflect.MapKey{}, fmt.Errorf("provided string was not `true` or `false`")
	}
	if err != nil {
		return protoreflect.MapKey{}, err
	}
	return v.MapKey(), nil
}
func scalarExpectation(fd protoreflect.FieldDescriptor) string {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return "a string"
	case protoreflect.BoolKind:
		return "a boolean"
	case protoreflect.BytesKind:
		return "a base64-encoded string"
	case protoreflect.FloatKind:
		return "a 32-bit floating point value"
	case protoreflect.DoubleKind:
		return "a 64-bit floating point value"
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return "a 32-bit signed integer"
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return "a 32-bit unsigned integer or decimal string"
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return "a 64-bit signed integer or decimal string"
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "a 64-bit unsigned integer or decimal string"
	case protoreflect.EnumKind:
		return "a string or integer"
	}
	return "a value"
}
func unexpected(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean `" + strconv.FormatBool(x) + "`"
	case string:
		return "string " + strconv.Quote(x)
	case *orderedjson.Object:
		return "map"
	case []any:
		return "sequence"
	case json.Number:
		if strings.ContainsAny(string(x), ".eE") {
			return "floating point `" + string(x) + "`"
		}
		return "integer `" + string(x) + "`"
	case float64:
		// serde_value uses Serde's WithDecimalPoint display (Rust Display,
		// fixed notation), distinct from serde_json's raw-number diagnostics.
		text := strconv.FormatFloat(x, 'f', -1, 64)
		if !strings.Contains(text, ".") && !math.IsInf(x, 0) && !math.IsNaN(x) {
			text += ".0"
		}
		return "floating point `" + text + "`"
	}
	return "value"
}
func dataError(message string) *serdejson.Error {
	return &serdejson.Error{Category: serdejson.Data, Message: message}
}
func locatedError(message string, raw []byte, n int) *serdejson.Error {
	line, col := 1, 0
	for _, b := range raw[:min(n, len(raw))] {
		if b == '\n' {
			line++
			col = 0
		} else {
			col++
		}
	}
	return &serdejson.Error{Category: serdejson.Data, Message: message, Line: line, Column: col}
}
func decodeBytes(s string) ([]byte, error) {
	alphabet := "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	index, b, reason := validateBase64(s, alphabet)
	if reason != "" && (b == '-' || b == '_') {
		index, b, reason = validateBase64(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_")
	}
	if reason != "" {
		if reason == "length" {
			return nil, fmt.Errorf("invalid base64: Invalid input length: %d", index)
		}
		return nil, fmt.Errorf("invalid base64: Invalid symbol %d, offset %d.", b, index)
	}
	canonical := strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(s, "="))
	value, err := base64.RawStdEncoding.DecodeString(canonical)
	return value, err
}
func validateBase64(s, alphabet string) (int, byte, string) {
	suffix := 0
	if len(s) > 0 {
		suffix = (len(s) - 1) / 4 * 4
	}
	for i := 0; i < suffix; i++ {
		if !strings.ContainsRune(alphabet, rune(s[i])) {
			return i, s[i], "symbol"
		}
	}
	symbols, firstPad := 0, -1
	for i := suffix; i < len(s); i++ {
		b := s[i]
		if b == '=' {
			if i-suffix < 2 {
				return i, b, "symbol"
			}
			if firstPad < 0 {
				firstPad = i
			}
			continue
		}
		if firstPad >= 0 {
			return firstPad, '=', "symbol"
		}
		if !strings.ContainsRune(alphabet, rune(b)) {
			return i, b, "symbol"
		}
		symbols++
	}
	if len(s) > 0 && symbols < 2 {
		return suffix + symbols, 0, "length"
	}
	return 0, 0, ""
}
func nullKind(fd protoreflect.FieldDescriptor) bool {
	return fd.Kind() == protoreflect.EnumKind && fd.Enum().FullName() == "google.protobuf.NullValue" || fd.Kind() == protoreflect.MessageKind && fd.Message().FullName() == "google.protobuf.Value"
}
