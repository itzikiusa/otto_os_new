package sourcehttp

import (
	"errors"
	"net/http"
	"time"

	"otto/internal/netguard"
)

// Options is copied at construction. Pool controls connection idleness only;
// request/context deadlines and feature-specific http.Client timeouts stay owned
// by the caller. Idle connection count and active concurrency remain unbounded.
type Options struct {
	IdleTimeout time.Duration
	// PreserveEmptyUserAgent retains an explicitly supplied empty source header.
	// It requires the matching opt-in connection factory for HTTP/2.
	PreserveEmptyUserAgent bool
}

func validateOptions(options Options) error {
	if options.IdleTimeout <= 0 {
		return errors.New("source HTTP idle timeout must be positive")
	}
	return nil
}

// New owns connections created by the narrow capability. It never receives a
// mutable guarded transport, changes target authorization, or installs a timeout.
func New(factory netguard.ClientConnFactory, options Options) (*Pool, error) {
	if err := validateOptions(options); err != nil {
		return nil, err
	}
	if factory == nil {
		return nil, errors.New("source HTTP connection factory is required")
	}
	return &Pool{factory: factory, connections: make(map[string][]*sourceHTTPConnection), idleTTL: options.IdleTimeout, preserveEmptyUserAgent: options.PreserveEmptyUserAgent}, nil
}

// Factory validates configuration before a guard client is constructed. Every
// returned pool delegates to New; malformed capabilities fail with a real error.
func Factory(options Options) (func(netguard.ClientConnFactory) http.RoundTripper, error) {
	if err := validateOptions(options); err != nil {
		return nil, err
	}
	return func(factory netguard.ClientConnFactory) http.RoundTripper {
		pool, err := New(factory, options)
		if err != nil {
			return failedTransport{err: err}
		}
		return pool
	}, nil
}

type failedTransport struct{ err error }

func (f failedTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }
