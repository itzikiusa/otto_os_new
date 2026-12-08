package jsoncodec

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"math"
	"strings"
	"testing"
)

func TestSourceEnumRejectsIntegralFloatAndMixedBase64Alphabet(t *testing.T) {
	descriptor, resolver := oracleDescriptors(t)
	for _, tc := range []struct{ body, want string }{
		{`{"choice":1.0}`, "invalid type: floating point `1.0`, expected a string or integer at line 1 column 13"},
		{`{"data":"A-+A"}`, "invalid base64: Invalid symbol 43, offset 2. at line 1 column 14"},
	} {
		_, err := Decode(descriptor, []byte(tc.body), resolver)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s got %v want %s", tc.body, err, tc.want)
		}
	}
}
func TestSourceNestedMessageUsesOneInheritedRecursionLimit(t *testing.T) {
	descriptor, resolver := oracleDescriptors(t)
	raw := strings.Repeat(`{"child":`, 128) + `{}` + strings.Repeat("}", 128)
	_, err := Decode(descriptor, []byte(raw), resolver)
	if err == nil || !strings.Contains(err.Error(), "recursion limit exceeded") {
		t.Fatal("source serde_json inherited nesting limit bypassed", err)
	}
}
func TestSourceWKTValueUnsetAndNonfiniteSerializationWrappers(t *testing.T) {
	_, resolver := oracleDescriptors(t)
	typ, err := resolver.FindMessageByName("google.protobuf.Value")
	if err != nil {
		t.Fatal(err)
	}
	message := dynamicpb.NewMessage(typ.Descriptor())
	pretty, err := Pretty(message, resolver)
	value, valueErr := ValueJSON(message, resolver)
	if err != nil || valueErr != nil || pretty != "null" || string(value) != "null" {
		t.Fatalf("unset got %q %q %v %v", pretty, value, err, valueErr)
	}
	message.Set(message.Descriptor().Fields().ByNumber(2), protoreflect.ValueOfFloat64(math.Inf(1)))
	pretty, err = Pretty(message, resolver)
	value, valueErr = ValueJSON(message, resolver)
	want := `{"error":"serialize response: cannot serialize non-finite double in google.protobuf.Value"}`
	if err != nil || valueErr != nil || pretty != want || string(value) != "null" {
		t.Fatalf("nonfinite got %q %q %v %v", pretty, value, err, valueErr)
	}
}

func TestRepeatedFloatIsAListAndRetainsSignedZero(t *testing.T) {
	source := `syntax="proto3";package extra;message Floats { repeated float items=1; }`
	descriptor, resolver := compileTestMessage(t, source, "extra.Floats")
	message, err := Decode(descriptor, []byte(`{"items":[0.1,-0.0,1.0]}`), resolver)
	if err != nil {
		t.Fatal(err)
	}
	value := message.Get(descriptor.Fields().ByNumber(1)).List()
	if value.Len() != 3 || float32(value.Get(0).Float()) != float32(0.1) || !math.Signbit(value.Get(1).Float()) {
		t.Fatal(value)
	}
	pretty, err := Pretty(message, resolver)
	want := "{\n  \"items\": [\n    0.1,\n    -0.0,\n    1.0\n  ]\n}"
	if err != nil || pretty != want {
		t.Fatalf("%s %v", pretty, err)
	}
}

func TestAnyBufferingUsesValueDuplicateCollapseBeforeTypedMessage(t *testing.T) {
	descriptor, resolver := oracleDescriptors(t)
	body := `{"any":{"child":{"a":"first","a":"last"},"@type":"type.googleapis.com/oracle.Message"}}`
	message, err := Decode(descriptor, []byte(body), resolver)
	if err != nil {
		t.Fatal("source buffers fields before @type as serde_value::Value (literal keys last-win)", err)
	}
	any := message.Get(descriptor.Fields().ByName("any")).Message()
	payload := dynamicpb.NewMessage(descriptor)
	if err := proto.Unmarshal(any.Get(any.Descriptor().Fields().ByNumber(2)).Bytes(), payload); err != nil {
		t.Fatal(err)
	}
	child := payload.Get(descriptor.Fields().ByName("child")).Message()
	if got := child.Get(descriptor.Fields().ByName("a")).String(); got != "last" {
		t.Fatal(got)
	}
}

func TestF32SourceFixedRangeDoesNotUseF64Range(t *testing.T) {
	for _, tc := range []struct {
		value float32
		want  string
	}{{1e-7, "1e-7"}, {1e-6, "0.000001"}, {1e12, "1000000000000.0"}, {1e13, "1e+13"}} {
		if got := string(float32JSON(tc.value)); got != tc.want {
			t.Errorf("%g got %s want %s", tc.value, got, tc.want)
		}
	}
}
func TestSourceEmptyRejectsFirstEntryInsteadOfIgnoringIt(t *testing.T) {
	descriptor, resolver := compileTestMessage(t, `syntax="proto3";package extra;import "google/protobuf/empty.proto";message EmptyHolder {google.protobuf.Empty value=1;}`, "extra.EmptyHolder")
	_, err := Decode(descriptor, []byte(`{"value":{"ignored":1}}`), resolver)
	if err == nil || !strings.Contains(err.Error(), "unexpected value in map") {
		t.Fatal(err)
	}
}
