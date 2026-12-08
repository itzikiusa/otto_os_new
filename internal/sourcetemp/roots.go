package sourcetemp

import (
	"errors"
	"os"
	"unicode/utf8"
)

// Roots retains the source's two distinct TMPDIR interpretations. Standard is
// Rust std::env::temp_dir's OS path. UTF8 is env::var("TMPDIR") or "/tmp", as
// used by the Eval result-file helper. Neither path is trimmed or cleaned.
type Roots struct{ Standard, UTF8 string }

var ErrNativeUnavailable = errors.New("source Darwin temporary directory requires native confstr support")

func FromCapturedTMPDIR(raw *string, standardFallback string) Roots {
	if raw == nil {
		return Roots{Standard: standardFallback, UTF8: "/tmp"}
	}
	out := Roots{Standard: *raw, UTF8: "/tmp"}
	if utf8.ValidString(*raw) {
		out.UTF8 = *raw
	}
	return out
}

// CaptureFromTMPDIR accepts an already captured raw environment value. Native
// fallback is queried only when it is absent, including on a no-cgo build.
func CaptureFromTMPDIR(raw *string) (Roots, error) {
	if raw != nil {
		return FromCapturedTMPDIR(raw, ""), nil
	}
	fallback, e := platformDefault()
	if e != nil {
		return Roots{}, e
	}
	return FromCapturedTMPDIR(nil, fallback), nil
}
func Capture() (Roots, error) {
	value, ok := os.LookupEnv("TMPDIR")
	if ok {
		return CaptureFromTMPDIR(&value)
	}
	return CaptureFromTMPDIR(nil)
}
