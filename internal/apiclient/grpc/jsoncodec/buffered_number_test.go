package jsoncodec

import (
	"math"
	"strings"
	"testing"
)

func TestBufferedMaterializedFloatKinds(t *testing.T) {
	desc, resolver := compileTestMessage(t, `syntax="proto3";package buffered;
import "google/protobuf/any.proto";import "google/protobuf/struct.proto";
message Payload { int64 i=1; uint64 u=2; double f=3; float small=4; enum E {ZERO=0;ONE=1;} E e=5; google.protobuf.Value value=6; repeated double list=7; }
message Message {google.protobuf.Any any=1;}`, "buffered.Message")
	body := `{"any":{"i":1.0,"u":1e0,"f":1000000000000000.1,"small":0.1,"value":0.1,"list":[-0.0,1.0],"@type":"type.googleapis.com/buffered.Payload"}}`
	m, err := Decode(desc, []byte(body), resolver)
	if err != nil {
		t.Fatal(err)
	}
	a := m.Get(desc.Fields().ByNumber(1)).Message()
	typ, err := resolver.FindMessageByName("buffered.Payload")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := DecodeWire(typ.Descriptor(), a.Get(a.Descriptor().Fields().ByNumber(2)).Bytes(), resolver)
	if err != nil {
		t.Fatal(err)
	}
	f := payload.Descriptor().Fields()
	if payload.Get(f.ByName("i")).Int() != 1 || payload.Get(f.ByName("u")).Uint() != 1 || payload.Get(f.ByName("f")).Float() != 1000000000000000.0 || float32(payload.Get(f.ByName("small")).Float()) != float32(0.1) {
		t.Fatal(payload)
	}
	value := payload.Get(f.ByName("value")).Message()
	if value.Get(value.Descriptor().Fields().ByNumber(2)).Float() != 0.1 {
		t.Fatal("buffered WKT numeric value lost", value)
	}
	list := payload.Get(f.ByName("list")).List()
	if list.Len() != 2 || !math.Signbit(list.Get(0).Float()) || list.Get(1).Float() != 1 {
		t.Fatal(list)
	}
	_, err = Decode(desc, []byte(`{"any":{"e":1.0,"@type":"type.googleapis.com/buffered.Payload"}}`), resolver)
	if err == nil || !strings.Contains(err.Error(), "Invalid type floating point `1.0`. Expected a string or integer") {
		t.Fatal("buffered enum must retain floating kind", err)
	}
}
