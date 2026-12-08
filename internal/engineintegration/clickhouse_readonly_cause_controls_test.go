//go:build otto_clickhouse_interop

package engineintegration

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	ch "github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"
)

func TestClickHouseReadonlyCauseControls(t *testing.T) {
	negatives := []error{nil, context.DeadlineExceeded, context.Canceled, fmt.Errorf("readonly context failed: %w", context.DeadlineExceeded), errors.New("dial tcp refused"), errors.New("dial tcp 127.0.0.1:164: connection refused"), errors.New("dial tcp readonly.example:1640: connection refused"), errors.New("Code: 1640. DB::Exception: unrelated (READONLY)"), errors.New("Code: 164. dial tcp readonly.example: connection refused"), errors.New("Code: 164 READONLY"), errors.New("read-only query refused"), errors.New("cannot change readonly"), errors.New("DB::Exception: unrelated error (READONLY)"), errors.New("Code: 164. DB::Exception: unrelated (READONLY_SETTING)"), errors.Join(&ch.Exception{Code: proto.ErrReadonly}, context.Canceled)}
	for _, err := range negatives {
		if nativeCLIReadonlyRejected(err, "", 0) {
			t.Fatal("unrelated error proved readonly", err)
		}
	}
	positives := []error{&ch.Exception{Code: proto.ErrReadonly, Name: "DB::Exception", Message: "Cannot modify readonly"}, fmt.Errorf("wrapped: %w", &ch.Exception{Code: proto.ErrReadonly}), errors.New("Code: 164. DB::Exception: Cannot modify 'readonly' setting in readonly mode. (READONLY)"), errors.New("native CLI exit status 164\nCode: 164. DB::Exception: Received from localhost. DB::Exception: Cannot modify setting. (READONLY) (version 26.7)"), errors.New("clickhouse: raw import is forbidden by read-only execution"), fmt.Errorf("wrapped: %w", errors.New("clickhouse: raw import is forbidden by read-only execution"))}
	for _, err := range positives {
		if !nativeCLIReadonlyRejected(err, "", 0) {
			t.Fatal("actual readonly cause rejected", err)
		}
		if nativeCLIReadonlyRejected(err, "native-end-of-stream", 0) || nativeCLIReadonlyRejected(err, "", 1) {
			t.Fatal("completion/partial data proved readonly")
		}
	}
	// This is the exact native-client envelope captured from the owned 26.7
	// TLS matrix, not a generic substring containing a readonly token.
	const observed = "clickhouse native format error: Error on processing query: Code: 164. DB::Exception: Cannot modify 'readonly' setting in readonly mode. (READONLY) (version 26.7.1.237 (official build))"
	observedErr := errors.New(observed)
	cases := []struct {
		name        string
		err         error
		completion  string
		outputBytes int
		want        bool
	}{
		{name: "observed_cli_processing_envelope", err: observedErr, want: true},
		{name: "observed_envelope_with_deadline_cause", err: errors.Join(observedErr, context.DeadlineExceeded)},
		{name: "observed_envelope_with_cancel_cause", err: errors.Join(observedErr, context.Canceled)},
		{name: "observed_envelope_with_completion", err: observedErr, completion: "native-end-of-stream"},
		{name: "observed_envelope_with_partial_output", err: observedErr, outputBytes: 1},
		{name: "near_code_1640", err: errors.New(strings.Replace(observed, "Code: 164.", "Code: 1640.", 1))},
		{name: "other_code_165", err: errors.New(strings.Replace(observed, "Code: 164.", "Code: 165.", 1))},
		{name: "missing_db_exception", err: errors.New(strings.Replace(observed, "DB::Exception:", "transport failure:", 1))},
		{name: "near_readonly_token", err: errors.New(strings.Replace(observed, "(READONLY)", "(READONLY_SETTING)", 1))},
		{name: "query_quoted_diagnostic", err: fmt.Errorf("query text: %q", observed)},
		{name: "query_text_before_code", err: errors.New(strings.Replace(observed, "query: Code:", "query: SELECT 'Code:", 1))},
		{name: "transport_text_before_envelope", err: errors.New("dial tcp readonly.example:1640: " + observed)},
		{name: "unapproved_bare_processing_banner", err: errors.New(strings.TrimPrefix(observed, "clickhouse native format error: "))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := nativeCLIReadonlyRejected(tc.err, tc.completion, tc.outputBytes); got != tc.want {
				t.Fatalf("readonly rejection got=%v want=%v: %v", got, tc.want, tc.err)
			}
		})
	}
}
