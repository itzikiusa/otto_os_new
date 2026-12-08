package netguard

import (
	"context"
	"fmt"
	"net/http"
	pinnedhttp2 "otto/third_party/http2-v0.61.0/http2"
)

// HTTP2Implementation selects an owned connection's protocol implementation.
// Zero retains the standard library. The candidate is explicit and local to
// this client: it changes no global registration or module replacement.
type HTTP2Implementation uint8

const (
	NativeHTTP2 HTTP2Implementation = iota
	ExperimentalPinnedHTTP2
)

type ConnectionFactoryOptions struct {
	HTTP2Implementation    HTTP2Implementation
	PreserveEmptyUserAgent bool
}

func configureHTTP2(transport *http.Transport, implementation HTTP2Implementation, preserveEmptyUserAgent bool) error {
	switch implementation {
	case NativeHTTP2:
		if preserveEmptyUserAgent {
			return fmt.Errorf("empty User-Agent preservation requires pinned HTTP/2")
		}
		return nil
	case ExperimentalPinnedHTTP2:
		h2, err := pinnedhttp2.ConfigureTransports(transport)
		if err == nil {
			h2.PreserveEmptyUserAgent = preserveEmptyUserAgent
		}
		return err
	default:
		return fmt.Errorf("unknown HTTP/2 implementation %d", implementation)
	}
}

type connectionFactoryErrorTransport struct{ err error }

func (t connectionFactoryErrorTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, t.err
}
func failedConnectionFactory(err error) ClientConnFactory {
	return func(*http.Request) (string, func(context.Context) (ClientConnection, error), error) {
		return "", nil, err
	}
}
