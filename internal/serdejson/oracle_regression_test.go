package serdejson_test

import (
	"otto/internal/serdejson"
	"testing"
)

// Eight actual pinned Rust-oracle mismatches, observed by coordinator before
// fixes. Source report SHA256: 31fc02da952780edd32fc969af43d5760e371aef6cc770568ae29c5149747e5c
// Synthetic fixture bytes only; no profile or credential payloads are read.
func TestObservedPinnedOracleRegressions(t *testing.T) {
	onboarding := serdejson.Schema{Name: "OnboardRootReq", Fields: []serdejson.Field{{Name: "password", Kind: serdejson.String, Required: true}, {Name: "display_name", Kind: serdejson.String, Nullable: true}}}
	revision := serdejson.Schema{Name: "Revision", Fields: []serdejson.Field{{Name: "revision", Kind: serdejson.Int64, Required: true}}}
	tests := []struct {
		id            string
		schema        serdejson.Schema
		raw           []byte
		category      serdejson.Category
		message, path string
		line, column  int
	}{
		{"onboard-invalid-utf8-before-bad-escape", onboarding, []byte{123, 34, 112, 97, 115, 115, 119, 111, 114, 100, 34, 58, 34, 255, 92, 113, 34, 125}, serdejson.Syntax, "password: invalid escape at line 1 column 16", "password", 1, 16},
		{"onboard-string-array", onboarding, []byte{123, 34, 112, 97, 115, 115, 119, 111, 114, 100, 34, 58, 91, 93, 125}, serdejson.Data, "password: invalid type: sequence, expected a string at line 1 column 12", "password", 1, 12},
		{"onboard-string-map", onboarding, []byte{123, 34, 112, 97, 115, 115, 119, 111, 114, 100, 34, 58, 123, 125, 125}, serdejson.Data, "password: invalid type: map, expected a string at line 1 column 12", "password", 1, 12},
		{"revision--0", revision, []byte{123, 34, 114, 101, 118, 105, 115, 105, 111, 110, 34, 58, 45, 48, 125}, serdejson.Data, "revision: invalid type: floating point `-0.0`, expected i64 at line 1 column 14", "revision", 1, 14},
		{"revision--9223372036854775809", revision, []byte{123, 34, 114, 101, 118, 105, 115, 105, 111, 110, 34, 58, 45, 57, 50, 50, 51, 51, 55, 50, 48, 51, 54, 56, 53, 52, 55, 55, 53, 56, 48, 57, 125}, serdejson.Data, "revision: invalid type: floating point `-9.223372036854776e+18`, expected i64 at line 1 column 32", "revision", 1, 32},
		{"revision-18446744073709551616", revision, []byte{123, 34, 114, 101, 118, 105, 115, 105, 111, 110, 34, 58, 49, 56, 52, 52, 54, 55, 52, 52, 48, 55, 51, 55, 48, 57, 53, 53, 49, 54, 49, 54, 125}, serdejson.Data, "revision: invalid type: floating point `1.8446744073709552e+19`, expected i64 at line 1 column 32", "revision", 1, 32},
		{"revision-1e0", revision, []byte{123, 34, 114, 101, 118, 105, 115, 105, 111, 110, 34, 58, 49, 101, 48, 125}, serdejson.Data, "revision: invalid type: floating point `1.0`, expected i64 at line 1 column 15", "revision", 1, 15},
		{"revision-1e100", revision, []byte{123, 34, 114, 101, 118, 105, 115, 105, 111, 110, 34, 58, 49, 101, 49, 48, 48, 125}, serdejson.Data, "revision: invalid type: floating point `1e+100`, expected i64 at line 1 column 17", "revision", 1, 17},
	}
	for _, tc := range tests {
		t.Run(tc.id, func(t *testing.T) {
			_, e := serdejson.Parse(tc.raw, tc.schema)
			if e == nil {
				t.Fatal("rewrite accepted an oracle-rejected synthetic fixture")
			}
			if e.Category != tc.category || e.Error() != tc.message || e.Path != tc.path || e.Line != tc.line || e.Column != tc.column {
				t.Fatalf("source oracle mismatch: got %q (%v %s %d:%d), want %q (%v %s %d:%d)", e.Error(), e.Category, e.Path, e.Line, e.Column, tc.message, tc.category, tc.path, tc.line, tc.column)
			}
		})
	}
}
