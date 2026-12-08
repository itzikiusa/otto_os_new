package chronotime

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func TestStrictRFC3339DetailedOriginalSourceTable(t *testing.T) {
	raw, e := os.ReadFile("testdata/strict-rfc3339-source.json")
	if e != nil {
		t.Fatal(e)
	}
	var fixture struct {
		Vectors []struct {
			Input       string
			LocalFields []int `json:"local_fields"`
			Error       string
		}
	}
	if e = json.Unmarshal(raw, &fixture); e != nil {
		t.Fatal(e)
	}
	if len(fixture.Vectors) != 56 {
		t.Fatal("retained Chrono source table", len(fixture.Vectors))
	}
	kinds := map[string]ParseErrorKind{"INVALID": ParseInvalid, "TOO_SHORT": ParseTooShort, "TOO_LONG": ParseTooLong, "OUT_OF_RANGE": ParseOutOfRange}
	messages := map[string]string{"INVALID": "input contains invalid characters", "TOO_SHORT": "premature end of input", "TOO_LONG": "trailing input", "OUT_OF_RANGE": "input is out of range"}
	for _, v := range fixture.Vectors {
		t.Run(v.Input, func(t *testing.T) {
			got, e := ParseRFC3339Detailed(v.Input)
			if v.Error != "" {
				var p *ParseError
				kind, known := kinds[v.Error]
				if !known {
					t.Fatal("unknown source error category", v.Error)
				}
				if !errors.As(e, &p) || p.Kind != kind {
					t.Fatal(v.Error, e)
				}
				if e.Error() != messages[v.Error] {
					t.Fatal(e)
				}
				sentinel := ErrSyntax
				if p.Kind == ParseOutOfRange {
					sentinel = ErrRange
				}
				if !errors.Is(e, sentinel) {
					t.Fatal("sentinel", e)
				}
				return
			}
			f := v.LocalFields
			want, err := build(f[0], f[1], f[2], f[3], f[4], f[5], uint32(f[6]), f[7]*3600)
			if err != nil {
				t.Fatal(err)
			}
			if e != nil || !got.Equal(want) {
				t.Fatal(got, e, want)
			}
			legacy, err := ParseRFC3339(v.Input)
			if err != nil || !legacy.Equal(got) {
				t.Fatal("strict legacy acceptance changed", legacy, err)
			}
		})
	}
}
func TestStrictRFC3339DetailedFailureOrderAndExactDisplay(t *testing.T) {
	for _, tc := range []struct {
		input, message string
		kind           ParseErrorKind
	}{
		{"yesterday", "premature end of input", ParseTooShort}, {"2026-01-01T00:00:00", "premature end of input", ParseTooShort},
		{"2026-00-30X00:00:00Zjunk", "input is out of range", ParseOutOfRange}, {"2026-02-30Txx:00:00Z", "input is out of range", ParseOutOfRange},
		{"2026-01-01T24:00:00.Z", "input contains invalid characters", ParseInvalid}, {"2026-01-01T24:00:00.", "premature end of input", ParseTooShort}, {"2026-01-01T24:00:00Zjunk", "input is out of range", ParseOutOfRange},
		{"2026-01-01T00:00:00+99:00x", "trailing input", ParseTooLong}, {"2026-01-01T00:00:00+99:00", "input is out of range", ParseOutOfRange}, {"2026-01-01T00:00:00+24:0x", "input contains invalid characters", ParseInvalid},
		{"2026-01-01T00:00:00+00:60x", "input is out of range", ParseOutOfRange}, {"2026-01-01T00:00:00+00:00 ", "trailing input", ParseTooLong}, {"2026-01-01T00:00:00Z\n", "trailing input", ParseTooLong},
		{"2026-01-01T00:00:00UTC", "input contains invalid characters", ParseInvalid}, {"2026-1-01T00:00:00Z", "input contains invalid characters", ParseInvalid},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, e := ParseRFC3339Detailed(tc.input)
			var p *ParseError
			if !errors.As(e, &p) || p.Kind != tc.kind || e.Error() != tc.message {
				t.Fatalf("got %v want %s (%v)", e, tc.message, tc.kind)
			}
		})
	}
}
func TestStrictRFC3339DetailedPreservesStrictGrammarAndLegacyErrorStages(t *testing.T) {
	for _, s := range []string{"0000-01-01T00:00:00+23:59", "9999-12-31t23:59:60.123456789987−23:59", "2026-01-01 12:00:00z"} {
		want, e := ParseRFC3339(s)
		if e != nil {
			t.Fatal(s, e)
		}
		got, e := ParseRFC3339Detailed(s)
		if e != nil || !got.Equal(want) {
			t.Fatal(s, got, e)
		}
	}
	for _, s := range []string{"+10000-01-01T00:00:00Z", "2026-1-1T1:1:1Z", "2026-01-01T00:00:00UTC", "2026-01-01T00:00:00+0000", " 2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z "} {
		if _, e := ParseRFC3339Detailed(s); e == nil {
			t.Fatal("relaxed acceptance leaked", s)
		}
	}
	for _, tc := range []struct {
		input string
		want  error
	}{{"2026-00-30X00:00:00Zjunk", ErrSyntax}, {"2026-02-30Txx:00:00Z", ErrSyntax}, {"2026-01-01T24:00:00Zjunk", ErrSyntax}, {"2026-02-30T00:00:00Z", ErrRange}, {"2026-01-01T00:00:00+99:00x", ErrSyntax}, {"2026-01-01T00:00:00+99:00", ErrRange}} {
		if _, e := ParseRFC3339(tc.input); e != tc.want {
			t.Fatal("legacy coarse error stage changed", tc.input, e, tc.want)
		}
	}
}
