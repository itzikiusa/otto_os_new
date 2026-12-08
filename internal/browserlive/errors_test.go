package browserlive

import (
	"errors"
	"otto/internal/browser"
	"testing"
)

func TestCDPErrorsMapToLiveSource(t *testing.T) {
	for _, tc := range []struct {
		input   error
		kind    LiveErrorKind
		message string
	}{{&browser.CDPError{Kind: browser.CDPTimeout, Message: "x"}, LiveTimeout, "timed out waiting for x"}, {&browser.CDPError{Kind: browser.CDPClosed}, LiveEngine, "browser engine unavailable: websocket closed"}, {&browser.CDPError{Kind: browser.CDPBlocked, Message: "h"}, LiveBlocked, "navigation to h blocked (SSRF guard)"}} {
		var got *LiveError
		if !errors.As(CDPLive(tc.input), &got) || got.Kind != tc.kind || got.Error() != tc.message {
			t.Fatal(got)
		}
	}
}
