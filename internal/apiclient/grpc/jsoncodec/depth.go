package jsoncodec

import (
	"bytes"
	"encoding/json"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"otto/internal/serdejson"
)

// Custom descriptor visitors compose separate shared-prefix calls. Carry the
// same serde_json container budget across those calls rather than reparsing the
// complete body (which would mask early typed/unknown-field diagnostics).
type decodeScope struct {
	Resolver
	depth int
}

func (s *decodeScope) FindMessageByName(name protoreflect.FullName) (protoreflect.MessageType, error) {
	if s.Resolver == nil {
		return nil, protoregistry.NotFound
	}
	return s.Resolver.FindMessageByName(name)
}
func (s *decodeScope) FindMessageByURL(url string) (protoreflect.MessageType, error) {
	if s.Resolver == nil {
		return nil, protoregistry.NotFound
	}
	return s.Resolver.FindMessageByURL(url)
}
func (s *decodeScope) FindExtensionByName(name protoreflect.FullName) (protoreflect.ExtensionType, error) {
	if s.Resolver == nil {
		return nil, protoregistry.NotFound
	}
	return s.Resolver.FindExtensionByName(name)
}
func (s *decodeScope) FindExtensionByNumber(name protoreflect.FullName, n protoreflect.FieldNumber) (protoreflect.ExtensionType, error) {
	if s.Resolver == nil {
		return nil, protoregistry.NotFound
	}
	return s.Resolver.FindExtensionByNumber(name, n)
}
func containerDepth(resolver Resolver) int {
	if s, ok := resolver.(*decodeScope); ok {
		return s.depth
	}
	return 0
}
func enterContainer(raw []byte, resolver Resolver) (func(), *serdejson.Error) {
	scope, ok := resolver.(*decodeScope)
	if !ok {
		return func() {}, nil
	}
	if scope.depth >= 127 {
		position := len(raw) - len(bytes.TrimLeft(raw, " \r\n\t")) + 1
		err := locatedError("recursion limit exceeded", raw, position)
		err.Category = serdejson.Syntax
		return func() {}, err
	}
	scope.depth++
	return func() { scope.depth-- }, nil
}
func messageContainer(desc protoreflect.MessageDescriptor, raw []byte) bool {
	trim := bytes.TrimLeft(raw, " \r\n\t")
	if len(trim) == 0 || trim[0] != '{' {
		return false
	}
	name := string(desc.FullName())
	if name == "google.protobuf.Value" || name == "google.protobuf.ListValue" {
		return false
	}
	return !isWellKnown(name) || name == "google.protobuf.Any" || name == "google.protobuf.Struct" || name == "google.protobuf.Empty"
}
func visitMap(raw []byte, resolver Resolver, onKey func(string) (serdejson.Field, *serdejson.Error)) (int, *serdejson.Error) {
	return serdejson.VisitMapPrefixAtDepth(raw, onKey, max(0, containerDepth(resolver)-1))
}
func fieldPrefix(raw []byte, field serdejson.Field, resolver Resolver) (json.RawMessage, int, *serdejson.Error) {
	return serdejson.DecodeFieldPrefixAtDepth(raw, field, containerDepth(resolver))
}
