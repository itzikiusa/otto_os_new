package jsoncodec

import (
	"testing"
)

func TestAnyRetainsSourcePartialProto2Payload(t *testing.T) {
	// The actual proto2 wire oracle accepts required-unset. Prost's dynamic
	// message encoder likewise does not run Go's required-field validation.
	desc, resolver := compileTestMessage(t, `syntax="proto2"; package partial;
import "google/protobuf/any.proto";
message Payload { required string required_text=1; optional int32 n=2; }
message Message { optional google.protobuf.Any any=1; }`, "partial.Message")
	for _, body := range []string{
		`{"any":{"@type":"type.googleapis.com/partial.Payload","n":7}}`,
		`{"any":{"n":7,"@type":"type.googleapis.com/partial.Payload"}}`,
	} {
		t.Run(body, func(t *testing.T) {
			m, err := Decode(desc, []byte(body), resolver)
			if err != nil {
				t.Fatal(err)
			}
			a := m.Get(desc.Fields().ByName("any")).Message()
			typ, err := resolver.FindMessageByName("partial.Payload")
			if err != nil {
				t.Fatal(err)
			}
			payload, err := DecodeWire(typ.Descriptor(), a.Get(a.Descriptor().Fields().ByNumber(2)).Bytes(), resolver)
			if err != nil {
				t.Fatal(err)
			}
			if payload.Has(payload.Descriptor().Fields().ByName("required_text")) || payload.Get(payload.Descriptor().Fields().ByName("n")).Int() != 7 {
				t.Fatal(payload)
			}
			got, err := ValueJSON(m, resolver)
			if err != nil || string(got) != `{"any":{"@type":"type.googleapis.com/partial.Payload","n":7}}` {
				t.Fatalf("%s %v", got, err)
			}
		})
	}
}
