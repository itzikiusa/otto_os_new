package chronotime

// ParseErrorKind names Chrono's scanner/construction failure categories.
type ParseErrorKind uint8

const (
	ParseOutOfRange ParseErrorKind = iota
	ParseImpossible
	ParseNotEnough
	ParseInvalid
	ParseTooShort
	ParseTooLong
)

// ParseError exposes chrono0.4.45's Display diagnostic without changing the
// historical ErrSyntax/ErrRange values returned by existing entrypoints.
type ParseError struct{ Kind ParseErrorKind }

func (e *ParseError) Error() string {
	switch e.Kind {
	case ParseOutOfRange:
		return "input is out of range"
	case ParseImpossible:
		return "no possible date and time matching input"
	case ParseNotEnough:
		return "input is not enough for unique date and time"
	case ParseInvalid:
		return "input contains invalid characters"
	case ParseTooShort:
		return "premature end of input"
	case ParseTooLong:
		return "trailing input"
	default:
		return "bad or unsupported format string"
	}
}
func (e *ParseError) Unwrap() error {
	if e.Kind == ParseOutOfRange {
		return ErrRange
	}
	return ErrSyntax
}

// ParseSerdeDateTime follows DateTime's relaxed FromStr visitor, including
// signed extended years, component whitespace and leap seconds. It returns a
// *ParseError with the source diagnostic; JSON visitor labels/paths/coordinates
// belong to the caller's typed extractor. Strict SQL parsing remains separate.
func ParseSerdeDateTime(s string) (Time, error) { return parseRelaxedMode(s, true) }

func parseFailure(detailed bool, kind ParseErrorKind, legacy error) error {
	if detailed {
		return &ParseError{Kind: kind}
	}
	return legacy
}
