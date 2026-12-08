package browser

import (
	"fmt"
	"unicode/utf8"
)

// SQLx's SQLite String requires TEXT storage and valid UTF-8. database/sql's
// default string destination would also coerce BLOB and numeric values.
// Keep this at the row-decoding boundary, including nullable String columns.
type sqliteText struct {
	required *string
	nullable **string
}

func (s sqliteText) Scan(value any) error {
	if value == nil && s.nullable != nil {
		*s.nullable = nil
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("SQLite String requires TEXT, got %T", value)
	}
	if !utf8.ValidString(text) {
		return fmt.Errorf("SQLite String contains invalid UTF-8")
	}
	if s.nullable != nil {
		*s.nullable = &text
	} else {
		*s.required = text
	}
	return nil
}

func scanBrowserRow(row rowScanner, destinations ...any) error {
	for i, destination := range destinations {
		switch p := destination.(type) {
		case *string:
			destinations[i] = sqliteText{required: p}
		case **string:
			destinations[i] = sqliteText{nullable: p}
		}
	}
	return row.Scan(destinations...)
}
