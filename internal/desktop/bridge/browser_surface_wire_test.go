package bridge

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSurfaceBuiltinMetadataPreservesRequiredOwnershipFields(t *testing.T) {
	want := map[string][]string{
		"browser_surface_transition": {"requestId", "lifetime", "revision", "desired"},
		"browser_surface_command":    {"requestId", "lifetime", "epoch", "sequence", "operation", "id"},
	}
	for _, command := range BuiltinCommands() {
		if fields, ok := want[command.Name]; ok {
			if !reflect.DeepEqual(command.required, fields) {
				t.Fatalf("%s metadata omits required identity fields: %v", command.Name, command.required)
			}
			delete(want, command.Name)
		}
	}
	if len(want) != 0 {
		t.Fatal("managed browser command metadata is missing", want)
	}
}

func TestSurfaceWireCanonicalOrdinalsNeverRoundThroughFloat(t *testing.T) {
	for _, value := range []string{"1", "9007199254740993", "18446744073709551615"} {
		if _, err := SurfaceOrdinal(value); err != nil {
			t.Fatalf("exact uint64 %q rejected: %v", value, err)
		}
	}
	for _, value := range []string{"", "0", "01", "+1", "-1", " 1", "1 ", "1.0", "1e1", "18446744073709551616"} {
		if _, err := SurfaceOrdinal(value); !errors.Is(err, ErrArguments) {
			t.Fatalf("noncanonical %q: %v", value, err)
		}
	}
}

func TestSurfaceWireTransitionsRejectAmbiguousOrForeignFields(t *testing.T) {
	const valid = `{"requestId":"L:r:9007199254740993","lifetime":"L","revision":"9007199254740993","desired":"resumed"}`
	args, err := decodeSurfaceTransition(json.RawMessage(valid))
	if err != nil || args.Revision != "9007199254740993" || args.Rect != nil {
		t.Fatalf("valid no-selection resume: %#v %v", args, err)
	}
	cases := []string{
		strings.Replace(valid, `"desired":"resumed"`, `"desired":"parked","desired":"resumed"`, 1),
		strings.Replace(valid, `"desired":"resumed"`, `"Desired":"resumed"`, 1),
		strings.Replace(valid, `"desired":"resumed"`, `"desired":"resumed","windowLabel":"main"`, 1),
		strings.Replace(valid, `"desired":"resumed"`, `"desired":null`, 1),
		strings.Replace(valid, `"desired":"resumed"`, `"desired":"resumed","selectedTab":"t0"`, 1),
		strings.Replace(valid, `"desired":"resumed"`, `"desired":"parked","selectedTab":"t0","rect":{"x":0,"y":0,"width":1,"height":1}`, 1),
		strings.Replace(valid, `"desired":"resumed"`, `"desired":"resumed","selectedTab":"t0","rect":{"x":0,"y":0,"width":0,"height":1}`, 1),
		strings.Replace(valid, `"revision":"9007199254740993"`, `"revision":9007199254740993`, 1),
		strings.Replace(valid, `L:r:9007199254740993`, `a-prior-request-id`, 1),
		valid + ` {}`,
	}
	for index, raw := range cases {
		if _, err := decodeSurfaceTransition(json.RawMessage(raw)); !errors.Is(err, ErrArguments) {
			t.Fatalf("ambiguous transition %d accepted: %s (%v)", index, raw, err)
		}
	}
}

func TestSurfaceWireCommandsHaveExactOperationOperands(t *testing.T) {
	const prefix = `"requestId":"L:e:E:s:1","lifetime":"L","epoch":"E","sequence":"1","id":"t0",`
	for _, tail := range []string{
		`"operation":"open","url":"https://example.test/","rect":{"x":-10,"y":0,"width":1,"height":2}`,
		`"operation":"bounds","rect":{"x":0,"y":0,"width":1,"height":2}`,
		`"operation":"navigate","url":"https://example.test/"`,
		`"operation":"eval","js":""`,
		`"operation":"show"`, `"operation":"hide"`, `"operation":"close"`, `"operation":"reload"`, `"operation":"devtools"`,
	} {
		if _, err := decodeSurfaceCommand(json.RawMessage(`{` + prefix + tail + `}`)); err != nil {
			t.Fatalf("valid operands %s: %v", tail, err)
		}
	}
	for _, tail := range []string{
		`"operation":"open","url":"https://example.test/"`,
		`"operation":"bounds","rect":{"x":0,"y":0,"width":1,"height":2,"scale":1}`,
		`"operation":"bounds","rect":{"x":0,"y":0,"width":1,"height":2,"x":1}`,
		`"operation":"navigate","url":null`,
		`"operation":"eval","js":null`,
		`"operation":"eval","js":"","url":"https://example.test/"`,
		`"operation":"show","rect":{"x":0,"y":0,"width":1,"height":2}`,
		`"operation":"close-all"`, `"operation":"hide-all"`,
		`"operation":"show","epoch":"OTHER"`,
		`"operation":"show","document":"chosen-by-page"`,
	} {
		if _, err := decodeSurfaceCommand(json.RawMessage(`{` + prefix + tail + `}`)); !errors.Is(err, ErrArguments) {
			t.Fatalf("invalid operands %s: %v", tail, err)
		}
	}
}
