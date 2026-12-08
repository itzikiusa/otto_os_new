package chronotime

import (
	"errors"
	"testing"
)

func TestSerdeDateTimeActualWorkflowDiagnostics(t *testing.T) {
	// Exact actual chrono0.4.45 errors, workflow state-oracle-output.jsonl:
	// state0435,0447,0459,0471,0483,0495 (plain Serde DTO mode).
	for _, tc := range []struct {
		input, message string
		kind           ParseErrorKind
	}{
		{"", "premature end of input", ParseTooShort},
		{"bad", "input contains invalid characters", ParseInvalid},
		{"2026-02-30T00:00:00Z", "input is out of range", ParseOutOfRange},
		{"2026-01-01", "premature end of input", ParseTooShort},
		{"2026-01-01T00:00:00", "premature end of input", ParseTooShort},
		{"2026-01-01T00:00:00+25:00", "input is out of range", ParseOutOfRange},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, err := ParseSerdeDateTime(tc.input)
			var diagnostic *ParseError
			if !errors.As(err, &diagnostic) || diagnostic.Kind != tc.kind || err.Error() != tc.message {
				t.Fatalf("got %v want %s (%v)", err, tc.message, tc.kind)
			}
			sentinel := ErrSyntax
			if tc.kind == ParseOutOfRange {
				sentinel = ErrRange
			}
			if !errors.Is(err, sentinel) {
				t.Fatal("sentinel missing", err)
			}
		})
	}
}

func TestSerdeDateTimeSourceScannerFailureOrder(t *testing.T) {
	// Source format/parse.rs parse_rfc3339_relaxed + scan.rs number/offset;
	// setter range errors occur immediately, calendar construction after tail.
	for _, tc := range []struct {
		input string
		kind  ParseErrorKind
	}{
		{"2026-13", ParseOutOfRange}, {"2026-00-02", ParseOutOfRange}, {"2026-01-00", ParseOutOfRange},
		{"2026-01-01X", ParseInvalid}, {"2026-01-01T24", ParseOutOfRange}, {"2026-01-01T00:60", ParseOutOfRange}, {"2026-01-01T00:00:61", ParseOutOfRange},
		{"2026-01-01T00:00:00.", ParseTooShort}, {"2026-01-01T00:00:00.Z", ParseInvalid},
		{"2026-01-01T00:00:00+", ParseTooShort}, {"2026-01-01T00:00:00+0", ParseTooShort}, {"2026-01-01T00:00:00+0x", ParseInvalid},
		{"2026-01-01T00:00:00+00", ParseTooShort}, {"2026-01-01T00:00:00+00:", ParseTooShort}, {"2026-01-01T00:00:00+00:6", ParseTooShort},
		{"2026-01-01T00:00:00+00:60x", ParseOutOfRange}, {"2026-01-01T00:00:00+00:00x", ParseTooLong},
		{"2026-01-01T00:00:00Zjunk", ParseTooLong}, {"2026-01-01T00:00:00UTCjunk", ParseTooLong},
		{"2026-02-30T00:00:00Zjunk", ParseTooLong}, {"2026-01-01T00:00:00+99:00x", ParseTooLong},
		{"10000-01-01T00:00:00Z", ParseInvalid}, {"+262143-01-01T00:00:00Z", ParseOutOfRange}, {"+2147483648-01-01T00:00:00Z", ParseOutOfRange},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, err := ParseSerdeDateTime(tc.input)
			var p *ParseError
			if !errors.As(err, &p) || p.Kind != tc.kind {
				t.Fatalf("got %v want %v", err, tc.kind)
			}
		})
	}
}

func TestSerdeDateTimeTrailingInputDiagnostic(t *testing.T) {
	_, err := ParseSerdeDateTime("2026-01-01T00:00:00Zjunk")
	if err == nil || err.Error() != "trailing input" {
		t.Fatal(err)
	}
}

func TestSerdeDateTimePreservesAcceptedSourceFormsAndLegacySentinels(t *testing.T) {
	for _, s := range []string{"2016-7-8t3:5:60.123456789987z", " +10000-1-2T 3: 4:5UTC ", "2026- 1- 2 3:4:5−00:30", "2026-01-01T00:00:00+0000"} {
		want, err := parseRelaxed(s)
		if err != nil {
			t.Fatal(s, err)
		}
		got, err := ParseSerdeDateTime(s)
		if err != nil || !got.Equal(want) {
			t.Fatal(s, got, err)
		}
	}
	for _, tc := range []struct {
		s    string
		want error
	}{{"2026-13", ErrSyntax}, {"2026-01-01T00:00:00Zjunk", ErrSyntax}, {"2026-02-30T00:00:00Z", ErrRange}} {
		_, err := parseRelaxed(tc.s)
		if err != tc.want {
			t.Fatalf("legacy %q got %v want sentinel %v", tc.s, err, tc.want)
		}
	}
}
