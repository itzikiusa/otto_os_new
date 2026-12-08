package jsoncodec

import (
	"fmt"
	"math"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// DecodeWire applies prost's descriptor-aware merge checks before the official
// protobuf decoder. In particular, Go otherwise treats a known field with an
// incorrect wire type as unknown. No scalar values are decoded here.
func DecodeWire(desc protoreflect.MessageDescriptor, raw []byte, resolver Resolver) (*dynamicpb.Message, error) {
	w := wireMerge{raw: raw, resolver: resolver}
	if err := w.message(desc, len(raw), 100, 0); err != nil {
		return nil, fmt.Errorf("failed to decode Protobuf message: %w", err)
	}
	normalized := raw
	if len(w.mapTags) != 0 {
		// Only the low three bits of a known map's tag differ. Preserve the
		// original tag width (including overlong encodings), every length and
		// all payload bytes; make one owned copy for all corrections together.
		normalized = append([]byte(nil), raw...)
		for _, offset := range w.mapTags {
			normalized[offset] = normalized[offset]&^7 | byte(protowire.BytesType)
		}
	}
	m := dynamicpb.NewMessage(desc)
	// Prost DynamicMessage does not reject an absent proto2 required field.
	// Our source recursion check counts nested messages, not the root message.
	if err := (proto.UnmarshalOptions{Resolver: resolver, AllowPartial: true, RecursionLimit: 10000}).Unmarshal(normalized, m); err != nil {
		return nil, fmt.Errorf("failed to decode Protobuf message: %w", err)
	}
	return m, nil
}

type wireMerge struct {
	raw      []byte
	i        int
	resolver Resolver
	mapTags  []int
}

func (w *wireMerge) varint() (uint64, error) {
	v, n := protowire.ConsumeVarint(w.raw[w.i:])
	if n < 0 {
		return 0, fmt.Errorf("invalid varint")
	}
	w.i += n
	return v, nil
}

func (w *wireMerge) key() (protowire.Number, protowire.Type, error) {
	v, err := w.varint()
	if err != nil {
		return 0, 0, err
	}
	if v > math.MaxUint32 {
		return 0, 0, fmt.Errorf("invalid key value: %d", v)
	}
	t := protowire.Type(v & 7)
	if t > protowire.Fixed32Type {
		return 0, 0, fmt.Errorf("invalid wire type value: %d", t)
	}
	n := protowire.Number(v >> 3)
	if n == 0 {
		return 0, 0, fmt.Errorf("invalid tag value: 0")
	}
	return n, t, nil
}

func wireName(t protowire.Type) string {
	return [...]string{"Varint", "SixtyFourBit", "LengthDelimited", "StartGroup", "EndGroup", "ThirtyTwoBit"}[t]
}
func expectedWire(k protoreflect.Kind) protowire.Type {
	switch k {
	case protoreflect.DoubleKind, protoreflect.Fixed64Kind, protoreflect.Sfixed64Kind:
		return protowire.Fixed64Type
	case protoreflect.FloatKind, protoreflect.Fixed32Kind, protoreflect.Sfixed32Kind:
		return protowire.Fixed32Type
	case protoreflect.StringKind, protoreflect.BytesKind, protoreflect.MessageKind:
		return protowire.BytesType
	case protoreflect.GroupKind:
		return protowire.StartGroupType
	default:
		return protowire.VarintType
	}
}
func checkWire(actual, expected protowire.Type) error {
	if actual != expected {
		return fmt.Errorf("invalid wire type: %s (expected %s)", wireName(actual), wireName(expected))
	}
	return nil
}

// Delimited prost merge loops keep the complete remaining buffer visible to
// child decoders and check the declared boundary after each complete child.
func (w *wireMerge) end() (int, error) {
	n, err := w.varint()
	if err != nil {
		return 0, err
	}
	if n > uint64(len(w.raw)-w.i) {
		return 0, fmt.Errorf("buffer underflow")
	}
	return w.i + int(n), nil
}
func (w *wireMerge) field(desc protoreflect.MessageDescriptor, n protowire.Number) protoreflect.FieldDescriptor {
	if f := desc.Fields().ByNumber(protoreflect.FieldNumber(n)); f != nil {
		return f
	}
	if w.resolver != nil {
		if ext, err := w.resolver.FindExtensionByNumber(desc.FullName(), protoreflect.FieldNumber(n)); err == nil {
			return ext.TypeDescriptor()
		}
	}
	return nil
}
func (w *wireMerge) message(desc protoreflect.MessageDescriptor, end, depth int, group protowire.Number) error {
	for w.i < end {
		start := w.i
		n, t, err := w.key()
		if err != nil {
			return err
		}
		if group != 0 && t == protowire.EndGroupType {
			if n != group {
				return fmt.Errorf("unexpected end group tag")
			}
			return nil
		}
		fd := w.field(desc, n)
		if fd == nil {
			if err := w.skip(n, t, depth); err != nil {
				return err
			}
		} else {
			if fd.IsMap() && t != protowire.BytesType {
				w.mapTags = append(w.mapTags, start)
			}
			if err := w.value(fd, t, depth); err != nil {
				return err
			}
		}
	}
	if group != 0 {
		return fmt.Errorf("buffer underflow")
	}
	if w.i != end {
		return fmt.Errorf("delimited length exceeded")
	}
	return nil
}

func (w *wireMerge) value(fd protoreflect.FieldDescriptor, t protowire.Type, depth int) error {
	if fd.IsMap() {
		// prost-reflect's Map branch intentionally does not check the tag's
		// wire type. Normalize only that tag for official Go materialization.
		end, err := w.end()
		if err != nil {
			return err
		}
		return w.message(fd.Message(), end, depth, 0)
	}
	expected := expectedWire(fd.Kind())
	if fd.IsList() && t == protowire.BytesType && expected != protowire.BytesType && expected != protowire.StartGroupType {
		end, err := w.end()
		if err != nil {
			return err
		}
		for w.i < end {
			if err := w.scalar(expected, false); err != nil {
				return err
			}
		}
		if w.i != end {
			return fmt.Errorf("delimited length exceeded")
		}
		return nil
	}
	if err := checkWire(t, expected); err != nil {
		return err
	}
	if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
		if depth == 0 {
			return fmt.Errorf("recursion limit reached")
		}
		if t == protowire.StartGroupType {
			return w.message(fd.Message(), len(w.raw), depth-1, protowire.Number(fd.Number()))
		}
		end, err := w.end()
		if err != nil {
			return err
		}
		return w.message(fd.Message(), end, depth-1, 0)
	}
	return w.scalar(t, fd.Kind() == protoreflect.StringKind)
}

func (w *wireMerge) scalar(t protowire.Type, text bool) error {
	switch t {
	case protowire.VarintType:
		_, err := w.varint()
		return err
	case protowire.Fixed32Type:
		_, n := protowire.ConsumeFixed32(w.raw[w.i:])
		if n < 0 {
			return fmt.Errorf("buffer underflow")
		}
		w.i += n
	case protowire.Fixed64Type:
		_, n := protowire.ConsumeFixed64(w.raw[w.i:])
		if n < 0 {
			return fmt.Errorf("buffer underflow")
		}
		w.i += n
	case protowire.BytesType:
		end, err := w.end()
		if err != nil {
			return err
		}
		if text && !utf8.Valid(w.raw[w.i:end]) {
			return fmt.Errorf("invalid string value: data is not UTF-8 encoded")
		}
		w.i = end
	default:
		return fmt.Errorf("unexpected end group tag")
	}
	return nil
}
func (w *wireMerge) skip(n protowire.Number, t protowire.Type, depth int) error {
	if depth == 0 {
		return fmt.Errorf("recursion limit reached")
	}
	if t == protowire.EndGroupType {
		return checkWire(t, protowire.StartGroupType)
	}
	if t != protowire.StartGroupType {
		return w.scalar(t, false)
	}
	for w.i < len(w.raw) {
		child, kind, err := w.key()
		if err != nil {
			return err
		}
		if kind == protowire.EndGroupType {
			if child != n {
				return fmt.Errorf("unexpected end group tag")
			}
			return nil
		}
		if err := w.skip(child, kind, depth-1); err != nil {
			return err
		}
	}
	return fmt.Errorf("buffer underflow")
}
