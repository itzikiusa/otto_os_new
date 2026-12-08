package jsoncodec

import (
	"encoding/json"
	"otto/internal/serdejson"
	"reflect"
	"testing"
)

func TestSharedPrefixVisitorRetainsEveryDuplicateAndTrailingInput(t *testing.T) {
	values := []string{}
	n, err := serdejson.VisitMapPrefix([]byte(`{"a":1,"a":2} garbage`), func(key string) (serdejson.Field, *serdejson.Error) {
		if key != "a" {
			t.Fatal(key)
		}
		return serdejson.Field{Kind: serdejson.Value, Validate: func(raw json.RawMessage) error { values = append(values, string(raw)); return nil }}, nil
	})
	if err != nil || n != 13 || !reflect.DeepEqual(values, []string{"1", "2"}) {
		t.Fatal(n, values, err)
	}
	raw, n, err := serdejson.DecodeFieldPrefix([]byte(` 1 trailing`), serdejson.Field{Kind: serdejson.Value})
	if err != nil || string(raw) != " 1" || n != 2 {
		t.Fatal(string(raw), n, err)
	}
}
func TestSharedPrefixVisitorKeyErrorPrecedesMalformedValue(t *testing.T) {
	_, err := serdejson.VisitMapPrefix([]byte(`{"unknown": [malformed`), func(key string) (serdejson.Field, *serdejson.Error) {
		return serdejson.Field{}, &serdejson.Error{Category: serdejson.Data, Message: "unrecognized field name '" + key + "'"}
	})
	if err == nil || err.Plain() != "unrecognized field name 'unknown' at line 1 column 10" {
		t.Fatal(err)
	}
}

func TestSharedIgnoredAnyPrefixRetainsSourceIgnoredValueRules(t *testing.T) {
	raw := []byte(`["\ud800",1e999] trailing`)
	_, n, err := serdejson.DecodeFieldPrefixAtDepth(raw, serdejson.Field{Kind: serdejson.IgnoredAny}, 3)
	if err != nil || n != len(`["\ud800",1e999]`) {
		t.Fatal(n, err)
	}
}
