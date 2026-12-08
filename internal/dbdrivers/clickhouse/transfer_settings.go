package clickhouse

import (
	"context"
	"fmt"

	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/sqlast"
)

// ValidateTransferSettings checks public transfer settings before connection
// resolution or metadata I/O. The driver applies this same policy on execution.
func ValidateTransferSettings(settings map[string]string) error {
	return rawtransfer.ValidateTransferSettings(settings)
}

// Reject service-owned controls while allowing scalar format/schema and tuning
// settings understood by the actual server, without a stale format allowlist.
func validateTransferSettings(settings map[string]string) error {
	return rawtransfer.ValidateTransferSettings(settings)
}

// prepareTransferSelect validates one complete upstream syntax tree, then uses
// the real tokenizer FORMAT operation. This is not authorization: the service's
// gates and the native server roles remain authoritative.
func prepareTransferSelect(ctx context.Context, parser sqlast.Parser, statement string) (string, error) {
	if parser == nil {
		return "", fmt.Errorf("clickhouse: SQL parser is required")
	}
	doc, e := parser.Parse(ctx, sqlast.Clickhouse, statement)
	if e != nil {
		return "", e
	}
	if doc == nil || len(doc.Statements) != 1 {
		return "", fmt.Errorf("clickhouse: transfer requires exactly one statement")
	}
	return outputFormatSQL(ctx, parser, statement, "Native")
}
