package serdejson_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"otto/internal/serdejson"
)

// Frozen source 1f2ef541.../crates/otto-core/src/access.rs: AccessPolicy/AccessRule.
// Typed nested schemas preserve error ordering; no deferred Raw second pass.
func accessSchema() serdejson.Schema {
	text := &serdejson.Field{Kind: serdejson.String}
	rule := &serdejson.Schema{Name: "AccessRule", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "subject_kind", Kind: serdejson.Enum, Variants: []string{"user", "group"}, Required: true},
		{Name: "subject_id", Kind: serdejson.String, Required: true},
		{Name: "effect", Kind: serdejson.Enum, Variants: []string{"allow", "deny"}, Required: true},
		{Name: "operations", Kind: serdejson.Array, Element: text, Required: true},
		{Name: "children", Kind: serdejson.Array, Element: text, Nullable: true},
		{Name: "grantable_operations", Kind: serdejson.Array, Element: text, Required: true},
		{Name: "credential_connection_id", Kind: serdejson.String, Nullable: true, Default: true},
	}}
	return serdejson.Schema{Name: "AccessPolicy", Fields: []serdejson.Field{
		{Name: "kind", Kind: serdejson.Enum, Variants: []string{"connection", "mcp_server", "aws_account", "k8s_cluster"}, Required: true},
		{Name: "resource_id", Kind: serdejson.String, Required: true},
		{Name: "mode", Kind: serdejson.Enum, Variants: []string{"legacy", "enforced"}, Required: true},
		{Name: "revision", Kind: serdejson.Int64, Required: true},
		{Name: "rules", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: rule}, Required: true},
	}}
}

const goodRule = `{"id":"r","subject_kind":"user","subject_id":"u","effect":"allow","operations":["read"],"grantable_operations":[]}`

func policy(rule string) string {
	return `{"kind":"connection","resource_id":"c","mode":"enforced","revision":1,"rules":[` + rule + `]}`
}
func TestNestedStructAndArrayKeepUnknownFieldTolerance(t *testing.T) {
	raw := policy(strings.TrimSuffix(goodRule, "}") + `,"future":"\ud800"}`)
	if _, e := serdejson.Parse([]byte(raw), accessSchema()); e != nil {
		t.Fatal(e)
	}
	raw = policy(strings.Replace(goodRule, `"operations":["read"]`, `"operations":["\ud800"]`, 1))
	if _, e := serdejson.Parse([]byte(raw), accessSchema()); e == nil || e.Category != serdejson.Syntax || e.Path != "rules[0].operations[0]" {
		t.Fatalf("nested Unicode error path/category: %v", e)
	}
}
func TestNestedTypedErrorPrecedesLaterMalformedOuterInput(t *testing.T) {
	raw := strings.TrimSuffix(policy(strings.Replace(goodRule, `"operations":["read"]`, `"operations":[false]`, 1)), "}") + `,"later":`
	if _, e := serdejson.Parse([]byte(raw), accessSchema()); e == nil || e.Category != serdejson.Data || e.Path != "rules[0].operations[0]" {
		t.Fatalf("nested data error masked by later syntax: %v", e)
	}
	raw = policy(strings.TrimSuffix(goodRule, "}") + `,"id":`)
	if _, e := serdejson.Parse([]byte(raw), accessSchema()); e == nil || e.Category != serdejson.Data || !strings.Contains(e.Error(), "duplicate field `id`") {
		t.Fatalf("nested duplicate masked by value: %v", e)
	}
}
func TestI64BoundariesAndNoFloatCoercion(t *testing.T) {
	schema := serdejson.Schema{Name: "Revision", Fields: []serdejson.Field{{Name: "revision", Kind: serdejson.Int64, Required: true}}}
	for _, number := range []string{"9223372036854775807", "-9223372036854775808"} {
		if _, e := serdejson.Parse([]byte(`{"revision":`+number+`}`), schema); e != nil {
			t.Fatal(e)
		}
	}
	for _, number := range []string{"9223372036854775808", "-9223372036854775809", "1.0", "1e0", "null", "true"} {
		if _, e := serdejson.Parse([]byte(`{"revision":`+number+`}`), schema); e == nil || e.Category != serdejson.Data {
			t.Fatalf("i64 accepted/coerced %q: %v", number, e)
		}
	}
}
func TestCustomScalarValidatorRunsBeforeLaterFields(t *testing.T) {
	calls := 0
	schema := serdejson.Schema{Name: "TimestampRecord", Fields: []serdejson.Field{{Name: "created_at", Kind: serdejson.String, Required: true, Validate: func(raw json.RawMessage) error { calls++; return errors.New("input contains invalid characters") }}}}
	_, e := serdejson.Parse([]byte(`{"created_at":"invalid","later":`), schema)
	if e == nil || e.Category != serdejson.Data || e.Path != "created_at" || !strings.Contains(e.Error(), "input contains invalid characters") || calls != 1 {
		t.Fatalf("custom scalar lost error order: calls=%d err=%v", calls, e)
	}
}
func TestNestedPositionalDefaultsAndRequiredOptionSlot(t *testing.T) {
	// AccessRule children is positional Option with NO default; the trailing
	// credential_connection_id has serde(default), so it may be omitted.
	raw := policy(`["r","user","u","allow",["read"],null,[]]`)
	if _, e := serdejson.Parse([]byte(raw), accessSchema()); e != nil {
		t.Fatal(e)
	}
	raw = policy(`["r","user","u","allow",["read"]]`)
	if _, e := serdejson.Parse([]byte(raw), accessSchema()); e == nil || e.Category != serdejson.Data {
		t.Fatalf("missing nested Option slot accepted: %v", e)
	}
}

func TestDerivedUnitEnumAcceptsSingleMemberNullMap(t *testing.T) {
	for _, raw := range []string{`"connection"`, `{"connection":null}`} {
		value, e := serdejson.ParseEnum([]byte(raw), []string{"connection", "mcp_server"})
		if e != nil || value != "connection" {
			t.Fatalf("source unit enum representation refused: %s %v", raw, e)
		}
	}
	for _, raw := range []string{`{}`, `{"connection":true}`, `{"connection":null,"mcp_server":null}`, `{"unknown":null}`} {
		if _, e := serdejson.ParseEnum([]byte(raw), []string{"connection", "mcp_server"}); e == nil {
			t.Fatalf("invalid unit enum map accepted: %s", raw)
		}
	}
}
