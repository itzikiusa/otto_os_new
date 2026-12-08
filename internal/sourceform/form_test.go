package sourceform

import (
	"reflect"
	"testing"
)

func TestSourceComponentsAreLenientPercentPlusAndLossyUTF8(t *testing.T) {
	for _, v := range [][2]string{{"a+b%3Bc", "a b;c"}, {"%GG%2", "%GG%2"}, {"%F0%90", "�"}, {"%ED%A0%80", "���"}, {"%00", "\x00"}, {"%FFx", "�x"}} {
		if got := DecodeComponent(v[0]); got != v[1] {
			t.Fatalf("%q got%q want%q", v[0], got, v[1])
		}
	}
}
func TestSourcePairsRetainDuplicateEncounterOrderAndIgnoreEmptySegments(t *testing.T) {
	got := Pairs("&&x=1&x=2&semi=a;b&unknown=%GG&bare&=v&&")
	want := []Pair{{"x", "1"}, {"x", "2"}, {"semi", "a;b"}, {"unknown", "%GG"}, {"bare", ""}, {"", "v"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}
