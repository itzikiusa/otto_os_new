package jsoncodec

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"strings"
	"testing"
)

// A known Any's byte payload is protobuf too. Normalize only its official wire
// representation for semantic equality, since ordinary map entry wire order is
// randomized in the source. This never changes response-text assertions.
func semanticMessage(t *testing.T, m proto.Message, resolver Resolver) proto.Message {
	t.Helper()
	clone := proto.Clone(m)
	normalizeAnyWire(t, clone.ProtoReflect(), resolver)
	return clone
}
func normalizeAnyWire(t *testing.T, m protoreflect.Message, resolver Resolver) {
	t.Helper()
	if m.Descriptor().FullName() == "google.protobuf.Any" {
		url := m.Get(m.Descriptor().Fields().ByNumber(1)).String()
		index := strings.LastIndexByte(url, '/')
		if index < 0 {
			t.Fatal("accepted source Any has invalid URL")
		}
		typ, err := resolver.FindMessageByName(protoreflect.FullName(url[index+1:]))
		if err != nil {
			t.Fatal(err)
		}
		payload := dynamicpb.NewMessage(typ.Descriptor())
		if err := (proto.UnmarshalOptions{Resolver: resolver}).Unmarshal(m.Get(m.Descriptor().Fields().ByNumber(2)).Bytes(), payload); err != nil {
			t.Fatal(err)
		}
		normalizeAnyWire(t, payload, resolver)
		wire, err := (proto.MarshalOptions{Deterministic: true}).Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		m.Set(m.Descriptor().Fields().ByNumber(2), protoreflect.ValueOfBytes(wire))
		return
	}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.IsMap() {
			if fd.MapValue().Kind() == protoreflect.MessageKind {
				v.Map().Range(func(_ protoreflect.MapKey, v protoreflect.Value) bool {
					normalizeAnyWire(t, v.Message(), resolver)
					return true
				})
			}
		} else if fd.Kind() == protoreflect.MessageKind {
			if fd.IsList() {
				for i := 0; i < v.List().Len(); i++ {
					normalizeAnyWire(t, v.List().Get(i).Message(), resolver)
				}
			} else {
				normalizeAnyWire(t, v.Message(), resolver)
			}
		}
		return true
	})
}
