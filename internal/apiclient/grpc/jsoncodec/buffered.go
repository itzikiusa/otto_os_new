package jsoncodec

import (
	"encoding/json"
	"fmt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"otto/internal/orderedjson"
	"sort"
	"strings"
)

// Any's fields before @type are captured as serde_value::Value by upstream.
// Its maps collapse duplicate literal keys and use BTree order. This visitor
// consumes that already captured value without JSON serialization/reparsing or
// a second number normalization. It adds no fresh JSON recursion budget.
func bufferedKeys(value *orderedjson.Object) []string {
	keys := []string{}
	value.Range(func(key string, _ any) bool { keys = append(keys, key); return true })
	sort.Strings(keys)
	return keys
}
func bufferedField(message *dynamicpb.Message, key string, value any, resolver Resolver) error {
	fd := message.Descriptor().Fields().ByJSONName(key)
	if fd == nil {
		fd = message.Descriptor().Fields().ByName(protoreflect.Name(key))
	}
	if fd == nil && resolver != nil && strings.HasPrefix(key, "[") && strings.HasSuffix(key, "]") {
		if e, err := resolver.FindExtensionByName(protoreflect.FullName(key[1 : len(key)-1])); err == nil && e.TypeDescriptor().ContainingMessage().FullName() == message.Descriptor().FullName() {
			fd = e.TypeDescriptor()
		}
	}
	if fd == nil {
		return fmt.Errorf("unrecognized field name '%s'", key)
	}
	if value == nil && !nullKind(fd) {
		return nil
	}
	converted, err := bufferedFieldValue(message, fd, value, resolver)
	if err != nil {
		return err
	}
	if oneof := fd.ContainingOneof(); oneof != nil && message.WhichOneof(oneof) != nil {
		return fmt.Errorf("multiple fields provided for oneof '%s'", oneof.Name())
	}
	if !fd.HasPresence() && !fd.IsMap() && !fd.IsList() && (fd.Kind() == protoreflect.FloatKind || fd.Kind() == protoreflect.DoubleKind) && converted.Float() == 0 {
		message.Clear(fd)
	} else {
		message.Set(fd, converted)
	}
	return nil
}
func bufferedFieldValue(owner *dynamicpb.Message, fd protoreflect.FieldDescriptor, value any, resolver Resolver) (protoreflect.Value, error) {
	if fd.IsList() {
		values, ok := value.([]any)
		if !ok {
			return protoreflect.Value{}, fmt.Errorf("Invalid type %s. Expected a list", unexpected(value))
		}
		list := owner.NewField(fd).List()
		for _, item := range values {
			v, err := bufferedScalar(fd, item, resolver)
			if err != nil {
				return protoreflect.Value{}, err
			}
			list.Append(v)
		}
		return protoreflect.ValueOfList(list), nil
	}
	if fd.IsMap() {
		values, ok := value.(*orderedjson.Object)
		if !ok {
			return protoreflect.Value{}, fmt.Errorf("Invalid type %s. Expected a map", unexpected(value))
		}
		mapped := owner.NewField(fd).Map()
		for _, key := range bufferedKeys(values) {
			mapKey, err := decodeMapKey(fd.MapKey(), key)
			if err != nil {
				return protoreflect.Value{}, err
			}
			item, _ := values.Get(key)
			v, err := bufferedScalar(fd.MapValue(), item, resolver)
			if err != nil {
				return protoreflect.Value{}, err
			}
			mapped.Set(mapKey, v)
		}
		return protoreflect.ValueOfMap(mapped), nil
	}
	return bufferedScalar(fd, value, resolver)
}
func bufferedScalar(fd protoreflect.FieldDescriptor, value any, resolver Resolver) (protoreflect.Value, error) {
	if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
		message, err := bufferedMessage(fd.Message(), value, resolver)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfMessage(message), nil
	}
	converted, err := convertScalar(fd, value)
	if _, ok := err.(*invalidType); ok {
		err = fmt.Errorf("Invalid type %s. Expected %s", unexpected(value), scalarExpectation(fd))
	}
	return converted, err
}
func bufferedMessage(desc protoreflect.MessageDescriptor, value any, resolver Resolver) (*dynamicpb.Message, error) {
	message := dynamicpb.NewMessage(desc)
	name := string(desc.FullName())
	fields := desc.Fields()
	set := func(n protoreflect.FieldNumber, v protoreflect.Value) { message.Set(fields.ByNumber(n), v) }
	switch name {
	case "google.protobuf.Value":
		switch v := value.(type) {
		case nil:
			set(1, protoreflect.ValueOfEnum(0))
		case bool:
			set(4, protoreflect.ValueOfBool(v))
		case string:
			set(3, protoreflect.ValueOfString(v))
		case json.Number:
			f, _ := numberFloat(v)
			set(2, protoreflect.ValueOfFloat64(f))
		case float64:
			set(2, protoreflect.ValueOfFloat64(v))
		case *orderedjson.Object:
			child, err := bufferedMessage(fields.ByNumber(5).Message(), v, resolver)
			if err != nil {
				return nil, err
			}
			set(5, protoreflect.ValueOfMessage(child))
		case []any:
			child, err := bufferedMessage(fields.ByNumber(6).Message(), v, resolver)
			if err != nil {
				return nil, err
			}
			set(6, protoreflect.ValueOfMessage(child))
		}
		return message, nil
	case "google.protobuf.Struct":
		object, ok := value.(*orderedjson.Object)
		if !ok {
			return nil, fmt.Errorf("Invalid type %s. Expected a map", unexpected(value))
		}
		fd := fields.ByNumber(1)
		mapped := message.NewField(fd).Map()
		for _, key := range bufferedKeys(object) {
			v, _ := object.Get(key)
			child, err := bufferedScalar(fd.MapValue(), v, resolver)
			if err != nil {
				return nil, err
			}
			mapped.Set(protoreflect.ValueOfString(key).MapKey(), child)
		}
		set(1, protoreflect.ValueOfMap(mapped))
		return message, nil
	case "google.protobuf.ListValue":
		converted, err := bufferedFieldValue(message, fields.ByNumber(1), value, resolver)
		if err != nil {
			return nil, err
		}
		set(1, converted)
		return message, nil
	case "google.protobuf.Empty":
		object, ok := value.(*orderedjson.Object)
		if !ok {
			return nil, fmt.Errorf("Invalid type %s. Expected an empty map", unexpected(value))
		}
		if object.Len() != 0 {
			return nil, fmt.Errorf("unexpected value in map")
		}
		return message, nil
	case "google.protobuf.Timestamp", "google.protobuf.Duration", "google.protobuf.FieldMask":
		text, ok := value.(string)
		if !ok {
			expect := "a rfc3339 timestamp string"
			if name == "google.protobuf.Duration" {
				expect = "a duration string"
			} else if name == "google.protobuf.FieldMask" {
				expect = "a field mask string"
			}
			return nil, fmt.Errorf("Invalid type %s. Expected %s", unexpected(value), expect)
		}
		raw, _ := json.Marshal(text)
		decoded, _, err := decodeWellKnown(desc, raw, resolver)
		if err != nil {
			return nil, fmt.Errorf("%s", err.Message)
		}
		return decoded, nil
	case "google.protobuf.Any":
		return bufferedAny(desc, value, resolver)
	}
	if isWellKnown(name) {
		converted, err := bufferedScalar(fields.ByNumber(1), value, resolver)
		if err != nil {
			return nil, err
		}
		set(1, converted)
		return message, nil
	}
	object, ok := value.(*orderedjson.Object)
	if !ok {
		return nil, fmt.Errorf("Invalid type %s. Expected a map", unexpected(value))
	}
	for _, key := range bufferedKeys(object) {
		item, _ := object.Get(key)
		if err := bufferedField(message, key, item, resolver); err != nil {
			return nil, err
		}
	}
	return message, nil
}
func bufferedAny(desc protoreflect.MessageDescriptor, value any, resolver Resolver) (*dynamicpb.Message, error) {
	object, ok := value.(*orderedjson.Object)
	if !ok {
		return nil, fmt.Errorf("Invalid type %s. Expected a map", unexpected(value))
	}
	typeValue, exists := object.Get("@type")
	if !exists {
		return nil, fmt.Errorf("missing field `@type`")
	}
	url, ok := typeValue.(string)
	if !ok {
		return nil, fmt.Errorf("Invalid type %s. Expected a string", unexpected(typeValue))
	}
	index := strings.LastIndexByte(url, '/')
	if index < 0 {
		return nil, fmt.Errorf("unsupported type url '%s': missing at least one '/'", url)
	}
	name := url[index+1:]
	typ, err := resolver.FindMessageByName(protoreflect.FullName(name))
	if err != nil {
		return nil, fmt.Errorf("message '%s' not found", name)
	}
	payload := dynamicpb.NewMessage(typ.Descriptor())
	if isWellKnown(name) {
		inner, exists := object.Get("value")
		if !exists {
			return nil, fmt.Errorf("missing field `value`")
		}
		payload, err = bufferedMessage(typ.Descriptor(), inner, resolver)
		if err != nil {
			return nil, err
		}
		for _, key := range bufferedKeys(object) {
			if key != "@type" && key != "value" {
				return nil, fmt.Errorf("unrecognized field name '%s'", key)
			}
		}
	} else {
		for _, key := range bufferedKeys(object) {
			if key != "@type" {
				inner, _ := object.Get(key)
				if err := bufferedField(payload, key, inner, resolver); err != nil {
					return nil, err
				}
			}
		}
	}
	wire, err := (proto.MarshalOptions{AllowPartial: true}).Marshal(payload)
	if err != nil {
		return nil, err
	}
	message := dynamicpb.NewMessage(desc)
	message.Set(desc.Fields().ByNumber(1), protoreflect.ValueOfString(url))
	message.Set(desc.Fields().ByNumber(2), protoreflect.ValueOfBytes(wire))
	return message, nil
}
