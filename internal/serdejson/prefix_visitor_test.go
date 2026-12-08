package serdejson

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPrefixMapVisitorDuplicateVisitsAndKeyErrorBeforeColon(t *testing.T) {
	var values []string
	n, e := VisitMapPrefix([]byte(`{"a":1,"a":2} trailing`), func(key string) (Field, *Error) {
		return Field{Kind: Value, Validate: func(raw json.RawMessage) error { values = append(values, key+":"+string(raw)); return nil }}, nil
	})
	if e != nil || n != 13 || !reflect.DeepEqual(values, []string{"a:1", "a:2"}) {
		t.Fatal(n, values, e)
	}
	callback := &Error{Category: Data, Message: "unknown key"}
	_, e = VisitMapPrefix([]byte(`{"unknown" [malformed`), func(string) (Field, *Error) { return Field{}, callback })
	if e == nil || e.Plain() != "unknown key at line 1 column 10" || callback.Line != 0 || callback.Column != 0 {
		t.Fatal(e, callback)
	}
	raw, n, e := DecodeFieldPrefix([]byte(` 1 trailing`), Field{Kind: Value})
	if e != nil || n != 2 || string(raw) != " 1" {
		t.Fatal(string(raw), n, e)
	}
}
