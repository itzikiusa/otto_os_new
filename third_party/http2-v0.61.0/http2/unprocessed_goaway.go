// Otto rewrite addition to the pinned x/net HTTP2 leaf.
// Distributed under the BSD-style license in ../LICENSE.

package http2

import "fmt"

// UnprocessedPeerGoAwayError is emitted only after a peer GOAWAY excludes this
// request's actual stream ID. A connection-wide GOAWAY snapshot does not prove
// non-delivery. Code may be non-NO_ERROR: retry policy belongs to the caller.
type UnprocessedPeerGoAwayError struct {
	Code         ErrCode
	LastStreamID uint32
	StreamID     uint32
	DebugData    string
	cause        error
}

func (e *UnprocessedPeerGoAwayError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return fmt.Sprintf("http2: peer GOAWAY %v excludes stream %d (last %d)", e.Code, e.StreamID, e.LastStreamID)
}

// Unwrap preserves the pinned transport's existing internal retry/error
// behavior. Applications classify this public typed proof, never that cause.
func (e *UnprocessedPeerGoAwayError) Unwrap() error { return e.cause }
