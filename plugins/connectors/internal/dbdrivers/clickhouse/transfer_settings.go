package clickhouse

import (
	"context"
	"fmt"
	"strings"

	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
)

// ValidateTransferSettings checks public transfer settings before connection
// resolution or metadata I/O. The driver applies this same policy on execution.
func ValidateTransferSettings(settings map[string]string) error {
	return validateTransferSettings(settings)
}

// Reject service-owned controls while allowing scalar format/schema and tuning
// settings understood by the actual server, without a stale format allowlist.
func validateTransferSettings(settings map[string]string) error {
	forbidden := map[string]bool{}
	for _, key := range []string{"replace_running_query", "replace_running_query_max_wait_ms", "query", "default_format", "role", "roles", "profile", "session_check", "access_token", "jwt", "jwt_token", "readonly", "allow_ddl", "allow_introspection_functions", "database", "user", "password", "query_id", "session_id", "session_timeout", "session_timezone", "quota_key", "max_execution_time", "timeout_overflow_mode", "max_result_rows", "result_overflow_mode", "log_queries", "log_query_settings", "send_profile_events", "framing_output_format", "compress", "decompress", "enable_http_compression", "stacktrace", "wait_end_of_query", "buffer_size"} {
		forbidden[key] = true
	}
	for key := range settings {
		lower := strings.ToLower(key)
		if key == "" || strings.HasPrefix(key, "__") || forbidden[lower] {
			return fmt.Errorf("clickhouse: transfer setting %q is service-owned", key)
		}
		for _, c := range key {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
				return fmt.Errorf("clickhouse: invalid transfer setting name")
			}
		}
		for _, prefix := range []string{"param_", "http_", "auth", "send_logs_", "s3_", "aws_", "azure_", "x_clickhouse_"} {
			if strings.HasPrefix(lower, prefix) {
				return fmt.Errorf("clickhouse: transfer setting %q is service-owned", key)
			}
		}
	}
	return nil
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
