package serdejson

import (
	"encoding/json"
	"testing"
)

func TestValidateUnsignedSourceDiagnosticsAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		raw        string
		bits       int
		name, want string
	}{
		{"0", 8, "u8", ""}, {"255", 8, "u8", ""}, {"256", 8, "u8", "invalid value: integer `256`, expected u8"},
		{"4294967295", 32, "u32", ""}, {"4294967296", 32, "u32", "invalid value: integer `4294967296`, expected u32"},
		{"18446744073709551615", 64, "u64", ""}, {"18446744073709551616", 64, "u64", "invalid type: floating point `1.8446744073709552e+19`, expected u64"},
		{"-1", 64, "usize", "invalid value: integer `-1`, expected usize"},
		{"-0", 64, "usize", "invalid type: floating point `-0.0`, expected usize"},
		{"1.0", 64, "usize", "invalid type: floating point `1.0`, expected usize"},
		{"1e2", 64, "usize", "invalid type: floating point `100.0`, expected usize"},
		{`"1"`, 64, "usize", `invalid type: string "1", expected usize`},
		{"true", 64, "usize", "invalid type: boolean `true`, expected usize"},
		{"null", 64, "usize", "invalid type: null, expected usize"},
		{"[]", 64, "usize", "invalid type: sequence, expected usize"},
		{"{}", 64, "usize", "invalid type: map, expected usize"},
		{" 42 \n", 64, "usize", ""},
		{"42 true", 64, "usize", "trailing characters"},
		{"01", 64, "usize", "invalid number"}, {"+1", 64, "usize", "expected value"},
		{"1e", 64, "usize", "EOF while parsing a value"}, {"1e999", 64, "usize", "number out of range"},
		{"", 64, "usize", "EOF while parsing a value"},
	} {
		t.Run(tc.name+"/"+tc.raw, func(t *testing.T) {
			e := ValidateUnsigned([]byte(tc.raw), tc.bits, tc.name)
			if tc.want == "" {
				if e != nil {
					t.Fatal(e)
				}
			} else if e == nil || e.Error() != tc.want {
				t.Fatal(e, tc.want)
			}
		})
	}
}

// Frozen coordinator-run serde_json151 oracle: 92 synthetic vectors, source SHA
// 02d26f617b97a23eca19926a17927aeb7681c1ad3b372efb91526ccd7d4e4833.
const unsignedOracleCases = "[{\"Name\":\"u8-0\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[48],\"Want\":\"\"},{\"Name\":\"u8-1\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[50,53,53],\"Want\":\"\"},{\"Name\":\"u8-2\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[50,53,54],\"Want\":\"invalid value: integer `256`, expected u8\"},{\"Name\":\"u8-3\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[52,50,57,52,57,54,55,50,57,53],\"Want\":\"invalid value: integer `4294967295`, expected u8\"},{\"Name\":\"u8-4\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[52,50,57,52,57,54,55,50,57,54],\"Want\":\"invalid value: integer `4294967296`, expected u8\"},{\"Name\":\"u8-5\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[49,56,52,52,54,55,52,52,48,55,51,55,48,57,53,53,49,54,49,53],\"Want\":\"invalid value: integer `18446744073709551615`, expected u8\"},{\"Name\":\"u8-6\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[49,56,52,52,54,55,52,52,48,55,51,55,48,57,53,53,49,54,49,54],\"Want\":\"invalid type: floating point `1.8446744073709552e+19`, expected u8\"},{\"Name\":\"u8-7\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[45,49],\"Want\":\"invalid value: integer `-1`, expected u8\"},{\"Name\":\"u8-8\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[45,48],\"Want\":\"invalid type: floating point `-0.0`, expected u8\"},{\"Name\":\"u8-9\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[49,46,48],\"Want\":\"invalid type: floating point `1.0`, expected u8\"},{\"Name\":\"u8-10\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[49,101,50],\"Want\":\"invalid type: floating point `100.0`, expected u8\"},{\"Name\":\"u8-11\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[34,49,34],\"Want\":\"invalid type: string \\\"1\\\", expected u8\"},{\"Name\":\"u8-12\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[116,114,117,101],\"Want\":\"invalid type: boolean `true`, expected u8\"},{\"Name\":\"u8-13\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[110,117,108,108],\"Want\":\"invalid type: null, expected u8\"},{\"Name\":\"u8-14\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[91,93],\"Want\":\"invalid type: sequence, expected u8\"},{\"Name\":\"u8-15\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[123,125],\"Want\":\"invalid type: map, expected u8\"},{\"Name\":\"u8-16\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[32,52,50,32,10],\"Want\":\"\"},{\"Name\":\"u8-17\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[52,50,32,116,114,117,101],\"Want\":\"trailing characters\"},{\"Name\":\"u8-18\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[48,49],\"Want\":\"invalid number\"},{\"Name\":\"u8-19\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[43,49],\"Want\":\"expected value\"},{\"Name\":\"u8-20\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[49,101],\"Want\":\"EOF while parsing a value\"},{\"Name\":\"u8-21\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[49,101,57,57,57],\"Want\":\"number out of range\"},{\"Name\":\"u8-22\",\"Bits\":8,\"Type\":\"u8\",\"Raw\":[],\"Want\":\"EOF while parsing a value\"},{\"Name\":\"u32-0\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[48],\"Want\":\"\"},{\"Name\":\"u32-1\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[50,53,53],\"Want\":\"\"},{\"Name\":\"u32-2\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[50,53,54],\"Want\":\"\"},{\"Name\":\"u32-3\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[52,50,57,52,57,54,55,50,57,53],\"Want\":\"\"},{\"Name\":\"u32-4\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[52,50,57,52,57,54,55,50,57,54],\"Want\":\"invalid value: integer `4294967296`, expected u32\"},{\"Name\":\"u32-5\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[49,56,52,52,54,55,52,52,48,55,51,55,48,57,53,53,49,54,49,53],\"Want\":\"invalid value: integer `18446744073709551615`, expected u32\"},{\"Name\":\"u32-6\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[49,56,52,52,54,55,52,52,48,55,51,55,48,57,53,53,49,54,49,54],\"Want\":\"invalid type: floating point `1.8446744073709552e+19`, expected u32\"},{\"Name\":\"u32-7\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[45,49],\"Want\":\"invalid value: integer `-1`, expected u32\"},{\"Name\":\"u32-8\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[45,48],\"Want\":\"invalid type: floating point `-0.0`, expected u32\"},{\"Name\":\"u32-9\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[49,46,48],\"Want\":\"invalid type: floating point `1.0`, expected u32\"},{\"Name\":\"u32-10\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[49,101,50],\"Want\":\"invalid type: floating point `100.0`, expected u32\"},{\"Name\":\"u32-11\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[34,49,34],\"Want\":\"invalid type: string \\\"1\\\", expected u32\"},{\"Name\":\"u32-12\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[116,114,117,101],\"Want\":\"invalid type: boolean `true`, expected u32\"},{\"Name\":\"u32-13\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[110,117,108,108],\"Want\":\"invalid type: null, expected u32\"},{\"Name\":\"u32-14\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[91,93],\"Want\":\"invalid type: sequence, expected u32\"},{\"Name\":\"u32-15\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[123,125],\"Want\":\"invalid type: map, expected u32\"},{\"Name\":\"u32-16\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[32,52,50,32,10],\"Want\":\"\"},{\"Name\":\"u32-17\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[52,50,32,116,114,117,101],\"Want\":\"trailing characters\"},{\"Name\":\"u32-18\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[48,49],\"Want\":\"invalid number\"},{\"Name\":\"u32-19\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[43,49],\"Want\":\"expected value\"},{\"Name\":\"u32-20\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[49,101],\"Want\":\"EOF while parsing a value\"},{\"Name\":\"u32-21\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[49,101,57,57,57],\"Want\":\"number out of range\"},{\"Name\":\"u32-22\",\"Bits\":32,\"Type\":\"u32\",\"Raw\":[],\"Want\":\"EOF while parsing a value\"},{\"Name\":\"u64-0\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[48],\"Want\":\"\"},{\"Name\":\"u64-1\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[50,53,53],\"Want\":\"\"},{\"Name\":\"u64-2\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[50,53,54],\"Want\":\"\"},{\"Name\":\"u64-3\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[52,50,57,52,57,54,55,50,57,53],\"Want\":\"\"},{\"Name\":\"u64-4\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[52,50,57,52,57,54,55,50,57,54],\"Want\":\"\"},{\"Name\":\"u64-5\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[49,56,52,52,54,55,52,52,48,55,51,55,48,57,53,53,49,54,49,53],\"Want\":\"\"},{\"Name\":\"u64-6\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[49,56,52,52,54,55,52,52,48,55,51,55,48,57,53,53,49,54,49,54],\"Want\":\"invalid type: floating point `1.8446744073709552e+19`, expected u64\"},{\"Name\":\"u64-7\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[45,49],\"Want\":\"invalid value: integer `-1`, expected u64\"},{\"Name\":\"u64-8\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[45,48],\"Want\":\"invalid type: floating point `-0.0`, expected u64\"},{\"Name\":\"u64-9\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[49,46,48],\"Want\":\"invalid type: floating point `1.0`, expected u64\"},{\"Name\":\"u64-10\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[49,101,50],\"Want\":\"invalid type: floating point `100.0`, expected u64\"},{\"Name\":\"u64-11\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[34,49,34],\"Want\":\"invalid type: string \\\"1\\\", expected u64\"},{\"Name\":\"u64-12\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[116,114,117,101],\"Want\":\"invalid type: boolean `true`, expected u64\"},{\"Name\":\"u64-13\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[110,117,108,108],\"Want\":\"invalid type: null, expected u64\"},{\"Name\":\"u64-14\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[91,93],\"Want\":\"invalid type: sequence, expected u64\"},{\"Name\":\"u64-15\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[123,125],\"Want\":\"invalid type: map, expected u64\"},{\"Name\":\"u64-16\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[32,52,50,32,10],\"Want\":\"\"},{\"Name\":\"u64-17\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[52,50,32,116,114,117,101],\"Want\":\"trailing characters\"},{\"Name\":\"u64-18\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[48,49],\"Want\":\"invalid number\"},{\"Name\":\"u64-19\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[43,49],\"Want\":\"expected value\"},{\"Name\":\"u64-20\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[49,101],\"Want\":\"EOF while parsing a value\"},{\"Name\":\"u64-21\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[49,101,57,57,57],\"Want\":\"number out of range\"},{\"Name\":\"u64-22\",\"Bits\":64,\"Type\":\"u64\",\"Raw\":[],\"Want\":\"EOF while parsing a value\"},{\"Name\":\"usize-0\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[48],\"Want\":\"\"},{\"Name\":\"usize-1\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[50,53,53],\"Want\":\"\"},{\"Name\":\"usize-2\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[50,53,54],\"Want\":\"\"},{\"Name\":\"usize-3\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[52,50,57,52,57,54,55,50,57,53],\"Want\":\"\"},{\"Name\":\"usize-4\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[52,50,57,52,57,54,55,50,57,54],\"Want\":\"\"},{\"Name\":\"usize-5\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[49,56,52,52,54,55,52,52,48,55,51,55,48,57,53,53,49,54,49,53],\"Want\":\"\"},{\"Name\":\"usize-6\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[49,56,52,52,54,55,52,52,48,55,51,55,48,57,53,53,49,54,49,54],\"Want\":\"invalid type: floating point `1.8446744073709552e+19`, expected usize\"},{\"Name\":\"usize-7\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[45,49],\"Want\":\"invalid value: integer `-1`, expected usize\"},{\"Name\":\"usize-8\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[45,48],\"Want\":\"invalid type: floating point `-0.0`, expected usize\"},{\"Name\":\"usize-9\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[49,46,48],\"Want\":\"invalid type: floating point `1.0`, expected usize\"},{\"Name\":\"usize-10\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[49,101,50],\"Want\":\"invalid type: floating point `100.0`, expected usize\"},{\"Name\":\"usize-11\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[34,49,34],\"Want\":\"invalid type: string \\\"1\\\", expected usize\"},{\"Name\":\"usize-12\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[116,114,117,101],\"Want\":\"invalid type: boolean `true`, expected usize\"},{\"Name\":\"usize-13\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[110,117,108,108],\"Want\":\"invalid type: null, expected usize\"},{\"Name\":\"usize-14\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[91,93],\"Want\":\"invalid type: sequence, expected usize\"},{\"Name\":\"usize-15\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[123,125],\"Want\":\"invalid type: map, expected usize\"},{\"Name\":\"usize-16\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[32,52,50,32,10],\"Want\":\"\"},{\"Name\":\"usize-17\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[52,50,32,116,114,117,101],\"Want\":\"trailing characters\"},{\"Name\":\"usize-18\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[48,49],\"Want\":\"invalid number\"},{\"Name\":\"usize-19\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[43,49],\"Want\":\"expected value\"},{\"Name\":\"usize-20\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[49,101],\"Want\":\"EOF while parsing a value\"},{\"Name\":\"usize-21\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[49,101,57,57,57],\"Want\":\"number out of range\"},{\"Name\":\"usize-22\",\"Bits\":64,\"Type\":\"usize\",\"Raw\":[],\"Want\":\"EOF while parsing a value\"}]"

func TestValidateUnsignedFrozenRustOracle(t *testing.T) {
	var cases []struct {
		Name string
		Bits int
		Type string
		Raw  []byte
		Want string
	}
	if e := json.Unmarshal([]byte(unsignedOracleCases), &cases); e != nil {
		t.Fatal(e)
	}
	if len(cases) != 92 {
		t.Fatal("source corpus missing", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			e := ValidateUnsigned(tc.Raw, tc.Bits, tc.Type)
			got := ""
			if e != nil {
				got = e.Error()
			}
			if got != tc.Want {
				t.Fatalf("raw %q: got %q want %q", tc.Raw, got, tc.Want)
			}
		})
	}
}
