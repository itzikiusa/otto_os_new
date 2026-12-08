package sourcehttp

import (
	"net/http"
	"time"

	"otto/internal/netguard"
)

// Keep historical fixture identifiers so their complete assertion/control-flow
// AST remains identical across the package move. There is one implementation.
type sourceHTTPPool = Pool

func newSourceHTTPPool(factory netguard.ClientConnFactory) *sourceHTTPPool {
	pool, err := New(factory, Options{IdleTimeout: 90 * time.Second})
	if err != nil {
		panic(err)
	} // fixture programmer error, never a runtime fallback
	return pool
}

func sourceHTTPConnectionFactory(owned *http.Transport) netguard.ClientConnFactory {
	return ConnectionFactory(owned)
}
