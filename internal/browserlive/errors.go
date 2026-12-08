package browserlive

import (
	"errors"
	"fmt"
	"otto/internal/browser"
)

type LiveErrorKind uint8

const (
	LiveUnsupported LiveErrorKind = iota
	LiveNotInstalled
	LiveInvalid
	LiveNotFound
	LiveConflict
	LiveTooMany
	LiveEngine
	LiveBlocked
	LiveAgentPaused
	LiveTimeout
)

type LiveError struct {
	Kind    LiveErrorKind
	Message string
	Limit   uint32
	Cause   error
}

func (e *LiveError) Error() string {
	switch e.Kind {
	case LiveUnsupported:
		return "remote live view is not supported on this platform (mac-arm64 only)"
	case LiveNotInstalled:
		return "no Chromium build is installed — enable remote live view first"
	case LiveInvalid, LiveConflict:
		return e.Message
	case LiveNotFound:
		return "no live session"
	case LiveTooMany:
		return fmt.Sprintf("too many live sessions (limit %d)", e.Limit)
	case LiveEngine:
		return "browser engine unavailable: " + e.Message
	case LiveBlocked:
		return "navigation to " + e.Message + " blocked (SSRF guard)"
	case LiveAgentPaused:
		return "the agent is paused while a person drives this tab"
	case LiveTimeout:
		return "timed out waiting for " + e.Message
	default:
		return e.Message
	}
}
func (e *LiveError) Unwrap() error { return e.Cause }
func CDPLive(err error) error {
	if err == nil {
		return nil
	}
	var cdp *browser.CDPError
	if errors.As(err, &cdp) {
		switch cdp.Kind {
		case browser.CDPTimeout:
			return &LiveError{Kind: LiveTimeout, Message: cdp.Message, Cause: err}
		case browser.CDPBlocked:
			return &LiveError{Kind: LiveBlocked, Message: cdp.Message, Cause: err}
		}
	}
	return &LiveError{Kind: LiveEngine, Message: err.Error(), Cause: err}
}
